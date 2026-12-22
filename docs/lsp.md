# Настройка навигации

Для новой установки из корня Helios достаточно `./install.sh --languages go`
([требования и варианты](../README.ru.md#установка-из-исходников)).
Шаги ручной сборки и настройки ниже в этом случае пропусти.
Установщик кладёт Drey и drey.toml в `~/.local/libexec/helios-managed`.

## Служба Drey

Для параллельных агентов рекомендуем `./install.sh --languages go --service`
(укажи свои языки). Служба запускается сразу и при входе пользователя.
Постоянно работает только прокси: языковые серверы запускаются по запросу
и выгружаются при простое. Отдельные процессы CLI и MCP используют общий
каталог `~/.hl-svc`. Команда `helios doctor` проверяет службу и её сокет.
После правки drey.toml дождись завершения запросов и перезапусти службу:

```sh
# macOS (графический сеанс)
launchctl kickstart -k "gui/$(id -u)/com.github.YegorMy.helios.drey"
# Linux
systemctl --user restart helios-drey.service
```

Без `--service` демон стартует по запросу в `~/.hl-run`. Если среда агента
завершает дочерние процессы вместе с командой, это может оборвать соседний
запрос к тому же демону. Без выбора языков служба не устанавливается.

## Контекст проекта

Helios сохраняет пути от корня Git. Если выбран подкаталог `source_root`,
в локальный снимок LSP также попадают файлы из его родительских каталогов
вплоть до корня Git, в зависимости от сервера:

- TypeScript: `tsconfig.json`, `jsconfig.json`, `package.json`;
- Go: `go.mod`, `go.sum`, `go.work`, `go.work.sum`;
- Rust: `Cargo.toml`, `Cargo.lock`;
- Python: `pyrightconfig.json`, `pyproject.toml`.

Действуют те же `exclude`, ограничения размера и содержимого. Векторный
индекс не расширяется. Соседние пакеты и произвольные файлы из `extends`
не подгружаются. Если они нужны, выбери общий родительский каталог.

## Ручная настройка

[На главную](../README.ru.md) · [English](lsp.en.md) · [Подключение MCP](mcp.ru.md)

Для примера нужны Git, Helios, Drey, Go и отдельно установленный
`gopls`. Для остальных языков настрой только нужные серверы. Векторы,
модели и команды `prepare` и `watch` здесь не участвуют.

Запускай анализаторы только на доверенных проектах. Они работают
с правами твоего пользователя, вызывают внешние программы и могут
читать зависимости вне проекта. Отбор исходников Helios — не песочница.

Для примера из README достаточно [gopls](https://go.dev/gopls/).
Если его ещё нет, после установки Helios выполни:

```sh
GOBIN="$HOME/.local/bin" go install golang.org/x/tools/gopls@latest
```

Укажи абсолютный путь к gopls в TOML ниже. `go install` может скачать
зависимости. Другие языковые серверы для этого примера не нужны.

## Собрать Drey

Helios обращается к языковому серверу через go-lsp и `drey serve`.
Нужны две поправки:

* [go-lsp #32](https://github.com/owenrumney/go-lsp/pull/32) разбирает
  числовой `textDocumentSync`, в том числе выключенную синхронизацию.
  [go.mod](../go.mod) выбирает форк на `0f38027d6d5b`. Собирай Helios
  из корня модуля, чтобы Go применил `replace`.
* [Drey #6](https://github.com/mario/drey/pull/6) позволяет клиенту
  завершиться, когда соединение уже закрыто, а stdin ещё открыт.
  Нужна указанная ниже ревизия, не просто версия 0.1.10.

Выбери новый каталог вне рабочего дерева. Нужны Rust и Cargo. Git
загрузит исходники, Cargo может скачать зависимости. Если исходники
этой ревизии и зависимости уже есть, выполни только сборку с
`--locked --offline` в каталоге Drey.

```sh
out=/absolute/path/to/helios-tools
rev=cc8cc998a27f00b5af1fadd09ffde8077a6f95c6
git init -q "$out/drey-src"
git -C "$out/drey-src" fetch --depth=1 https://github.com/YegorMy/drey.git "$rev"
git -C "$out/drey-src" checkout -q --detach "$rev"
cargo build --manifest-path "$out/drey-src/Cargo.toml" --release --locked --target-dir "$out/build"
```

Исполняемый файл — `$out/build/release/drey`. Не запускай `drey install`:
заменять команды языковых серверов в системе не нужно.

## На машине

В целевом репозитории узнай путь к **проектному** файлу:

```sh
repo=$(git rev-parse --show-toplevel)
helios config-path --repo "$repo"
```

Если это `…/helios/projects/<id>.json`, то **машинный** файл —
`…/helios/lsp.json`, на уровень выше. Создай недостающие каталоги.
В JSON и TOML ниже подставь свои абсолютные пути без `~` и переменных оболочки.

```json
{
  "drey": "/opt/helios-tools/build/release/drey",
  "config": "/home/me/.config/helios/drey.toml",
  "runtime_dir": "/home/me/.hl-run"
}
```

Выдели короткий каталог `runtime_dir` только для Helios: путь вместе с
`/daemon.sock` должен поместиться в адрес Unix-сокета. Не используй
каталог Drey из редактора. В файл `config` запиши TOML.
Команды должны указывать на настоящие серверы, не на обёртки Drey.
В `PATH` нужны каталоги соответствующих инструментов, включая Node.js
для Pyright и TypeScript.
Пакет `typescript` нужен не новее 6.x: в 7.x нет `tsserver.js`, и
`typescript-language-server` с ним не запускается. Пустые `root_markers`
оставляют анализатор в корне подготовленной копии.

```toml
[daemon]
idle_timeout_secs = 150
max_backends = 4

[server.gopls]
command = "/opt/bin/gopls"
root_markers = []
[server.gopls.env]
PATH = "/opt/go/bin:/usr/bin:/bin"
GOPROXY = "off"
GONOPROXY = "none"
GOTOOLCHAIN = "local"

[server.rust-analyzer]
command = "/opt/bin/rust-analyzer"
root_markers = []
[server.rust-analyzer.env]
PATH = "/opt/rust/bin:/usr/bin:/bin"
CARGO_NET_OFFLINE = "true"

[server.pyright]
command = "/opt/bin/pyright-langserver"
args = ["--stdio"]
root_markers = []
[server.pyright.env]
PATH = "/opt/bin:/usr/bin:/bin"

[server.typescript]
command = "/opt/bin/typescript-language-server"
args = ["--stdio"]
root_markers = []
[server.typescript.env]
PATH = "/opt/bin:/usr/bin:/bin"
npm_config_offline = "true"
```

Первый запрос запускает выделенный демон. Он наследует окружение
запустившего его процесса и читает TOML один раз. После изменения
TOML или окружения дождись окончания запросов и останови именно
этот демон. Следующий запрос запустит его заново. Для примера выше:

```sh
DREY_RUNTIME_DIR=/home/me/.hl-run /opt/helios-tools/build/release/drey status --json
DREY_RUNTIME_DIR=/home/me/.hl-run /opt/helios-tools/build/release/drey stop
```

В примере Drey освобождает простаивающий сервер при периодической
уборке после 150 секунд простоя. При запуске ещё одного сервера
вытеснение возможно и раньше. Четыре сервера — мягкий предел,
не ограничение потребления памяти.

После настройки [попробуй первый запрос](../README.ru.md#найти-место-вызова-локально).

## В проекте

Для TypeScript и JavaScript Helios по умолчанию передаёт
`tsserver.useSyntaxServer: "never"` в `initialization_options`. Пока проект
загружается, отдельный синтаксический сервер может пропустить вызовы
в неоткрытых файлах или показать импорт вместо определения. Первый запрос
к семантическому серверу может занять больше времени. Чтобы вернуть
автоматический выбор, задай `"tsserver": {"useSyntaxServer": "auto"}`
в `lsp.servers.typescript.initialization_options`.

Helios принимает `.js`, `.jsx`, `.cjs`, `.mjs`, `.ts`, `.tsx`, `.cts` и `.mts`. Для функций, объявленных в JavaScript, `incoming` и `references` работают и без `tsconfig.json` или `jsconfig.json`: Helios ищет имя в тексте снимка и проверяет каждое место через `definition`. Так находятся и вызовы через `module.exports` и `require`, которые TypeScript сам не связывает.

Эти вызовы Helios в CommonJS не покажет: функция передана параметром или в объекте зависимостей (`deps.load()`), переименована при импорте (`const { load: read } = require('./lib.cjs')` — `references` покажет строку импорта, но не вызовы `read()`), модуль экспортирует саму функцию и получает при импорте другое имя, путь в `require` вычисляется или лежит в переменной (`require(LIB)`, `require(path.join(__dirname, 'lib.cjs'))` — `references` такие места тоже не покажет). Поэтому ноль вызовов не доказывает, что функция не используется: проверь имя текстовым поиском. Без конфига в ES-модулях не найдутся и вызовы из файлов, где исходного имени нет совсем, например если функцию переименовал промежуточный реэкспорт.

Для простого примера с Go раздел `lsp` можно опустить. Если он нужен,
добавь его в **проектный** файл, сохранив остальные поля. Пример
отключает скрипты сборки и процедурные макросы Rust, автоматическую
загрузку типов TypeScript и задаёт интерпретатор Python.

```json
{
  "lsp": {
    "timeout_ms": 60000,
    "servers": {
      "rust-analyzer": {
        "initialization_options": {
          "cargo": {"buildScripts": {"enable": false}},
          "procMacro": {"enable": false},
          "checkOnSave": false
        }
      },
      "pyright": {
        "configuration": {
          "python": {"pythonPath": "/opt/bin/python3"},
          "python.analysis": {"extraPaths": ["special"]}
        }
      },
      "typescript": {
        "initialization_options": {"disableAutomaticTypingAcquisition": true}
      }
    }
  }
}
```

`initialization_options` получает сервер при инициализации.
`configuration` задаёт ответы на запросы `workspace/configuration`:
ключ — полное имя секции, например `python.analysis`, а не вложенный
путь. Для незаданной секции сервер получает `null`. Если для разрешения
импортов нужны зависимости, подготовь их локально. Не все возможности
сборки доступны с этими настройками.

По умолчанию на пакет отводится 60 секунд. Первый запрос может занять
больше времени, чем повторный: например, Helios ждёт от нового
rust-analyzer сигнала `quiescent`. Если загрузка не укладывается
в срок, увеличь `lsp.timeout_ms` перед повтором.

[Попробовать на маленьком проекте](quickstart.md#подготовить-пример).
