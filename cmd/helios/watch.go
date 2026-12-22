package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/watch"
)

func runWatch(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("watch", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	folder := flags.String("folder", "", "")
	remove := flags.String("remove", "", "")
	list := flags.Bool("list", false, "")
	serve := flags.Bool("serve", false, "")
	baseRef := flags.String("base-ref", "", "")
	codeChunk := flags.String("code-chunk", "", "")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err = io.WriteString(out, usage)
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	set := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	actions := 0
	for _, chosen := range []bool{set["folder"], set["remove"], *list, *serve} {
		if chosen {
			actions++
		}
	}
	switch {
	case actions != 1:
		return errors.New("watch requires exactly one of --folder, --list, --remove or --serve")
	case set["base-ref"] && !set["folder"]:
		return errors.New("--base-ref requires --folder")
	case set["code-chunk"] && !*serve:
		return errors.New("--code-chunk requires --serve")
	case set["folder"] && *folder == "":
		return errors.New("--folder must not be empty")
	case set["remove"] && *remove == "":
		return errors.New("--remove must not be empty")
	}
	if *serve {
		ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		// A closed log must fail the write, not kill the service and its retry pauses.
		sigpipe := make(chan os.Signal, 1)
		signal.Notify(sigpipe, syscall.SIGPIPE)
		defer signal.Stop(sigpipe)
		return watch.Serve(ctx, *codeChunk, out, os.Stderr)
	}
	var result any
	var err error
	switch {
	case *list:
		result, err = watch.ReadList()
	case set["folder"]:
		result, err = watch.Add(ctx, *folder, *baseRef)
	default:
		result, err = watch.Remove(ctx, *remove)
	}
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(result)
}

func runKey(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, err := io.WriteString(out, usage)
		return err
	}
	if len(args) != 0 {
		return errors.New("key takes no arguments; it reads the key from stdin")
	}
	key, err := io.ReadAll(in)
	if err != nil {
		return fmt.Errorf("read key: %w", err)
	}
	return semantic.StoreVoyageKey(string(key))
}
