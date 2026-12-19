import { createInterface } from 'node:readline'
import { extname } from 'node:path'
import { chunk, LANGUAGE_EXTENSIONS } from 'code-chunk'

const lines = createInterface({ input: process.stdin, crlfDelay: Infinity })
for await (const line of lines) {
  try {
    const { path, text, options } = JSON.parse(line)
    const ext = extname(path)
    const chunks = Object.hasOwn(LANGUAGE_EXTENSIONS, ext)
      ? await chunk(path, text, options)
      : []
    const fragments = chunks.map((item) => ({
      path,
      startLine: item.lineRange.start + 1,
      endLine: item.lineRange.end + 1,
      text: item.text,
      input: item.contextualizedText,
      language: item.context.language ?? ext.slice(1),
      kind: item.context.entities[0]?.type ?? '',
      scope: item.context.scope.map((entity) => entity.name).reverse().join(' > '),
    }))
    process.stdout.write(`${JSON.stringify({ fragments })}\n`)
  } catch (error) {
    process.stdout.write(`${JSON.stringify({ error: String(error) })}\n`)
  }
}
