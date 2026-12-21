# Why use a language server instead of a call graph?

[English](../README.md) · [Русский](../README.ru.md)

When changing a signature you need each call site, not just a list of callers.
In our examples, Codebase Memory (CBM) kept one edge for five calls from
`handle` to `send`. In Go, it also linked `errors.New` to a different package's
`New`. That's why Helios now asks the language server about the selected
snapshot instead of maintaining a separate graph.

In a sample of 69 known Go and Rust call sites, Helios `1baa4a6` returned
53. CBM missed ten repeated calls and four inside `tokio::try_join!`;
Helios filtered out another two. In a separate run, `gopls` and
`rust-analyzer` found all 69 via `incomingCalls`. That's a result for this
sample, not a guarantee. Read the source and check coverage before relying
on a negative result.

## Почему мы отказались от графа CBM

Раньше Helios использовал Codebase Memory (CBM) для навигации. Граф помогал
найти определения, импорты и связанные файлы. Но для изменения сигнатуры
нужен ответ на другой вопрос: **в каких местах вызывают именно эту функцию?**

Например, если `handle` пять раз вызывает `send`, в графе CBM для этой
пары функций остаётся одна связь с первой строкой вызова. Ещё одна проблема —
одноимённые функции: в примере на Go граф связал `errors.New` с `New`
из другого пакета. Поэтому отсутствие связи не доказывает, что вызовов
нет, а найденную цель стоит сверить с исходником.

Граф Helios (`1baa4a6`) показал 53 из 69 заранее выбранных мест вызова
в Go и Rust. Десять повторных вызовов и четыре вызова внутри
`tokio::try_join!` отсутствовали в данных CBM, ещё две верные связи
отфильтровал сам Helios. В отдельном эксперименте `gopls` и `rust-analyzer`
нашли все 69 мест через `incomingCalls`. Это результат на конкретных
примерах, а не гарантия полноты. Сверяй результаты с исходниками:
сервер может не увидеть часть проекта или не поддерживать нужную операцию.
