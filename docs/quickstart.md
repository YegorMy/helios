# От определения к месту вызова

Найдём определение `Price` в маленьком репозитории на Go, а потом
узнаем, кто её вызывает и на какой строке. Поиск работает по графу
**одного коммита Git**. Незакоммиченные изменения в снимок не входят.
Сеть, векторная БД и доступ к системе задач для поиска не нужны.

## Подготовить пример

Нужны Git, Go 1.26 с зависимостями из `go.mod` и локальный исполняемый
файл Codebase Memory с командами `cli index_repository` и `cli query_graph`.
Из корня Helios собери команду во временный каталог. В `cbm` подставь
путь к исполняемому файлу Codebase Memory. Выполняй команды в одной
оболочке, чтобы сохранить значения `demo` и `repo`.

```sh
cbm=/absolute/path/to/codebase-memory-mcp
demo=$(mktemp -d)
demo=$(cd "$demo" && pwd -P)
repo="$demo/example"
go build -o "$demo/helios" ./cmd/helios
git init -q "$repo"
cat > "$repo/price.go" <<'GO'
package example

func Price() int { return 10 }

func Total() int {
    return Price()
}
GO
git -C "$repo" add price.go
git -C "$repo" -c user.name=Example -c user.email=example@example.invalid commit -qm "Add prices"
"$demo/helios" index --repo "$repo" --cbm "$cbm"
```

`index` вернёт полный SHA в поле `revision`. По умолчанию это `HEAD`
рабочего дерева из `--repo`. Другой коммит можно выбрать через
`--revision REV`. Снимки лежат в подкаталоге `helios` пользовательского
кеша, а не в репозитории. У связанных рабочих деревьев один снимок
на один и тот же коммит. Для его чтения CBM уже не нужен.

## Найти функцию и перейти к вызывающему коду

`research` читает из stdin один JSON-объект до конца потока и пишет
ответ в stdout. Если запускаешь команду из программы, закрой stdin
после передачи вопроса.

```sh
printf '%s\n' '{"question":"Где определена Price?","local":true}' |
  "$demo/helios" research --repo "$repo"
```

В `hits` найди определение `Price`: `price.go`, строка 3. Передай
`path` и `symbol` этого результата в списках `paths` и `symbols`,
чтобы запросить **входящие** вызовы именно этой функции:

```sh
printf '%s\n' '{"paths":["price.go"],"symbols":["Price"],"relation":"calls","direction":"incoming","local":true}' |
  "$demo/helios" research --repo "$repo"
```

В ответе `Total` на строке 5. Поле `hits[].reasons[].call_line` указывает
на строку 6: там находится сам вызов `Total → Price`. Направление
`outgoing` показало бы функции, которые вызывает сама `Price`.
Чтобы оба запроса относились к одному коммиту даже при смене ветки,
передай SHA из `index` в поле `revision` каждого запроса.

## Использовать тот же поиск по MCP

Выбери в клиенте MCP транспорт stdio. Следующая команда напечатает
путь к программе и аргументы, по одному в строке:

```sh
printf '%s\n' "$demo/helios" mcp --repo "$repo"
```

Первую строку передай как исполняемый файл, остальные три — как
отдельные аргументы. Используй тот же каталог кеша, что при индексации.
Клиент сам запустит процесс и установит соединение. В этой сессии
вызови `research_code` дважды: сначала передай первый JSON из примера
CLI, затем подставь найденные `path` и `symbol` во второй. Результат
смотри в `structuredContent`. Проект задаётся при запуске сервера,
а не в аргументах инструмента.

## Если ничего не нашлось

* `graph.status=unavailable`, `graph.reason=not_indexed` — нет снимка
  выбранного коммита. Выполни `index` для него или укажи SHA уже
  построенного снимка. Ни один запрос сам не запускает индексацию.
* `graph.status=exact` и `hits: []` — граф относится к запрошенному SHA,
  но в нём нет совпадений. Это не доказывает, что в коде нет зависимости.
* `semantic.reason=local` — запрошен только локальный поиск.
