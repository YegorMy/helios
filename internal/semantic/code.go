package semantic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type CodeChunkOptions struct {
	MaxChunkSize  int    `json:"maxChunkSize"`
	OverlapLines  int    `json:"overlapLines"`
	ContextMode   string `json:"contextMode"`
	SiblingDetail string `json:"siblingDetail"`
	FilterImports bool   `json:"filterImports"`
}

type CodeChunker struct {
	ctx     context.Context
	cmd     *exec.Cmd
	input   io.WriteCloser
	output  *json.Decoder
	stderr  bytes.Buffer
	work    string
	options CodeChunkOptions
	closed  bool
}

// StartCodeChunks starts one local chunker for a sequential series of files.
// Close must be called when the series is complete.
func StartCodeChunks(ctx context.Context, module string, options CodeChunkOptions) (*CodeChunker, error) {
	module, err := filepath.Abs(module)
	if err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp("", "helios-code-chunk-")
	if err != nil {
		return nil, err
	}
	c := &CodeChunker{ctx: ctx, work: work, options: options}
	c.cmd = exec.CommandContext(ctx, "node", module)
	c.cmd.Dir = filepath.Dir(module)
	c.cmd.Env = []string{
		"HOME=" + work, "TMPDIR=" + work, "XDG_CONFIG_HOME=" + work,
		"XDG_CACHE_HOME=" + work, "XDG_DATA_HOME=" + work,
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=en_US.UTF-8",
	}
	c.cmd.Stderr = &c.stderr
	c.input, err = c.cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(work)
		return nil, err
	}
	output, err := c.cmd.StdoutPipe()
	if err != nil {
		c.input.Close()
		os.RemoveAll(work)
		return nil, err
	}
	c.output = json.NewDecoder(output)
	if err = c.cmd.Start(); err != nil {
		c.input.Close()
		os.RemoveAll(work)
		return nil, fmt.Errorf("start code chunker: %w", err)
	}
	return c, nil
}

// Chunk sends captured source text to the running process.
func (c *CodeChunker) Chunk(path, text string) ([]Fragment, error) {
	if c.closed {
		return nil, fmt.Errorf("code chunker is closed")
	}
	request := struct {
		Path    string           `json:"path"`
		Text    string           `json:"text"`
		Options CodeChunkOptions `json:"options"`
	}{path, text, c.options}
	if err := json.NewEncoder(c.input).Encode(request); err != nil {
		return nil, c.processError(err)
	}
	var response struct {
		Fragments []Fragment `json:"fragments"`
		Error     string     `json:"error"`
	}
	if err := c.output.Decode(&response); err != nil {
		return nil, c.processError(err)
	}
	if response.Error != "" {
		return nil, fmt.Errorf("code chunker: %s", response.Error)
	}
	return response.Fragments, nil
}

func (c *CodeChunker) processError(err error) error {
	waitErr := c.Close()
	if c.ctx.Err() != nil {
		return c.ctx.Err()
	}
	if waitErr != nil {
		return waitErr
	}
	return fmt.Errorf("code chunker: %w", err)
}

// Close closes the input and waits for the chunker to exit.
func (c *CodeChunker) Close() error {
	if c.closed {
		return nil
	}
	c.closed = true
	c.input.Close()
	err := c.cmd.Wait()
	os.RemoveAll(c.work)
	if c.ctx.Err() != nil {
		return c.ctx.Err()
	}
	if err != nil {
		if message := strings.TrimSpace(c.stderr.String()); message != "" {
			return fmt.Errorf("code chunker: %s: %w", message, err)
		}
		return fmt.Errorf("code chunker: %w", err)
	}
	return nil
}
