# Подключение Helios через MCP

[На главную](../README.ru.md) · [English](mcp.md)

Оба инструмента работают через **stdio**. Клиент запускает один процесс
Helios на корень Git. Если открыть другой проект, путь сам не сменится.
Для второго репозитория добавь сервер с другим именем и путём.
Устанавливать фоновую службу MCP или открывать порт не нужно.

1. [Собери Helios](../README.ru.md#установка-из-исходников).
2. Настрой [локальную навигацию](lsp.md), [поиск по смыслу](voyage.ru.md)
   или оба. Регистрация сама не ставит языковые серверы и не строит индекс.
3. В репозитории, по которому хочешь искать, выполни в одном терминале:

```sh
h="$HOME/.local/bin/helios"
repo=$(git rev-parse --show-toplevel)
```

Проверь `"$h" --help`. Команда `printf '%s\n' "$h" "$repo"` покажет два
абсолютных пути для примеров ниже. **Впиши только запись Helios в существующие
настройки**, не дублируй родительский раздел. Не коммить свои пути и ключи.

## Claude Code

```sh
claude mcp add --scope local --transport stdio helios -- "$h" mcp --repo "$repo"
```

[Локальная регистрация](https://code.claude.com/docs/en/mcp) действует только для тебя в этом
проекте. Проверь `/mcp` в Claude Code. Чтобы убрать сервер, выполни в этом же
проекте `claude mcp remove --scope local helios`.

## Codex

Для одного [доверенного проекта](https://developers.openai.com/codex/config-basic/) добавь
[таблицу](../examples/mcp/codex.toml) в `.codex/config.toml`:

```toml
[mcp_servers.helios]
command = "/absolute/path/to/helios"
args = ["mcp", "--repo", "/absolute/path/to/repo"]
# Voyage AI only:
# env_vars = ["VOYAGEAI_API_KEY"]
```

Другой вариант — регистрация **для пользователя** через [Codex CLI](https://developers.openai.com/codex/mcp/):

```sh
codex mcp add helios -- "$h" mcp --repo "$repo"
```

Выбери один способ. Если добавить сервер через CLI, он будет смотреть в
тот же репозиторий даже из другого проекта. Проверь `codex mcp list` или
`/mcp`. Для отмены регистрации через CLI выполни `codex mcp remove helios`.
Если добавлял таблицу в файл, удали её.

## Claude Desktop

В [настройках локальных серверов](https://modelcontextprotocol.io/docs/develop/connect-local-servers) открой
Settings → Developer → Edit Config. Перенеси
[запись из `mcpServers`](../examples/mcp/desktop-cursor.json) в
`claude_desktop_config.json`. Полностью закрой приложение и открой заново.
Используй локальную настройку, а не URL удалённого подключения.

## Cursor

Добавь [запись из `mcpServers`](../examples/mcp/desktop-cursor.json) в
[`.cursor/mcp.json`](https://cursor.com/guides/coding-agent-mcp) проекта. Проверь команду перед
включением сервера.

## VS Code

Добавь [запись из `servers`](../examples/mcp/vscode.json) в
[`.vscode/mcp.json`](https://code.visualstudio.com/docs/agents/reference/mcp-configuration). Ключ здесь называется `servers`,
не `mcpServers`. Запусти сервер из списка MCP.

## OpenCode

Добавь [локальный сервер](../examples/mcp/opencode.json) в
[`opencode.json`](https://opencode.ai/docs/mcp-servers/) проекта. Здесь `command` — массив
из пути к программе и её аргументов.

## Проверка

Переподключи клиент. В списке инструментов должны появиться **`lsp_search`**
и **`vector_search`**, возможно с префиксом клиента. Это все инструменты.
Индекс и кеш обслуживаются через CLI.

Например, если настроен gopls и выбран репозиторий самого Helios, попроси
клиент вызвать `lsp_search` с такими аргументами:

```json
{"requests":[{"op":"symbols","path":"internal/research/lsp.go"}]}
```

В `structuredContent.results[0].hits` ищи `LSP`. В другом проекте укажи
его файл от корня Git. Аргумент `repo` в запрос не добавляй. Тот же JSON
можно подать на stdin команды `helios lsp --repo "$repo"`, чтобы отличить
проблему клиента от проблемы языкового сервера.

- **Нет инструментов?** Проверь абсолютные пути, журнал клиента и доверие
  к проекту. При ручном запуске `helios mcp` ждёт сообщений MCP, а не
  обычного JSON-запроса CLI. В приложении и терминале может отличаться `PATH`.
- **Не та версия?** Проверь `revision`. Для сохранённых правок добавь
  `"worktree":true` рядом с `requests` или `question`. Отдельно проверь
  [покрытие индекса](voyage.ru.md). Перезапусти сервер после смены настроек.
- **Используешь Voyage AI?** Процессу сервера нужна переменная окружения
  `VOYAGEAI_API_KEY`. Передай её по имени, если клиент это умеет (пример
  для Codex выше), или используй хранилище секретов клиента. Не вставляй ключ
  в запрос, общий файл или аргументы команды. Не повторяй платный запрос
  ради проверки двух интерфейсов.

## Короткая инструкция для агента

[Примеры: от вопроса до ответа со ссылками на код](agent-examples.ru.md)

> Точную строку ищи по тексту. Если знаешь только поведение и проект разрешает
> сетевой поиск, спроси `vector_search` и прочитай найденный код. Для связей
> используй `lsp_search` на той же версии. Отличай прямые вызовы от передачи
> функции и вызовов через интерфейс. Чтобы узнать значение параметра, найди
> присваивание, а не только проверку. Покажи решающие строки исходника.
> Когда ответа достаточно, остановись.
