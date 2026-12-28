# Действия, массовое редактирование, импорт/экспорт и аудит

Flint закрывает повседневные операционные задачи админки без ручного написания
однотипных контроллеров: серверные действия над записями, предпросмотр команд,
табличное редактирование, двухфазный импорт/экспорт CSV/XLSX и аудит с откатом.

## Серверные действия (`Action`, `FormAction`, `.Effect`)

Для публикации, архивации, выставления счёта или отправки PDF-квитанции объявите
типизированное действие на ресурсе (или сгенерируйте заготовку через
`go run . flint:make:action PublishPost --form`):

- **`flint.Action[T]`** и **`flint.FormAction[T, In]`** — версионное обновление
  записи или группы строк с явным белым списком изменяемых колонок `.Writes(...)`.
  В модальном окне поддерживаются `Text`, `Textarea`, `Integer`, `Decimal`,
  `Float`, `Date`, `DateTime`, `Color`, `Boolean`, `Tags`, `KeyValue`,
  `JSONRepeater`, динамический поиск `.ChoiceLoader(field, fn)` на строителе
  действия и загрузка файла `fields.ActionFile(key, label, maxBytes, mediaTypes, options...)`
  (`flint.ActionFileValue`).
- **`flint.EffectAction[T]`** и **`flint.FormEffectAction[T, In]`** (режим
  `.Effect(...)`) — действие с побочным эффектом без мутации колонок модели:
  возвращает `flint.ActionEffect` с уведомлением (`Notice`), локальным
  редиректом (`RedirectURL`), скачиванием файла (`Download`) или `OperationID`
  фоновой задачи.
- **Изоляция и безопасность:** перед выполнением сервер повторно проверяет
  политику действия, область видимости строки и ревизию записи. В режиме `RolePreview` все
  действия (включая `.Effect`) скрываются и возвращают HTTP 403; в MCP
  `.Effect`-действия помечаются `SideEffectOnly: true` и никогда не выполняются
  на этапе dry-run предпросмотра.

```go
type SendReceiptInput struct {
    Recipient string
    DueDate   string
}

sendReceipt := flint.FormEffectAction[Order, SendReceiptInput]("send-receipt", "Отправить счёт").
    Authorize(canSendReceipt).
    Fields(
        fields.Text("recipient", "Email получателя", fields.Required()),
        fields.Date("due_date", "Срок оплаты"),
    ).
    Effect(func(ctx context.Context, order Order, in SendReceiptInput) (flint.ActionEffect, error) {
        pdf, err := invoices.RenderPDF(ctx, order, in.DueDate)
        if err != nil {
            return flint.ActionEffect{}, err
        }
        return flint.ActionEffect{
            Download: &flint.ActionDownload{
                Filename:    fmt.Sprintf("order-%d.pdf", order.ID),
                ContentType: "application/pdf",
                Data:        pdf,
            },
        }, nil
    })
```

Для вызова зарегистрированного действия со своей кастомной страницы используйте
`flint.DescribeAction` на Go и компонент `RecordActionButton` в React/Vue.

## Хуки жизненного цикла, `CollectionActions` и `PanelActions`

- **`BeforeSave` и `AfterCommit` на `flint.Resource[T]`:** `BeforeSave` запускается
  при `Create`, `Update`, `BatchEdit` и preview/apply `Import` (сохраняя
  валидность HMAC-подписей планов); `AfterCommit` регистрируется через
  `db.AfterCommit` после фиксации транзакции (`Create`, `Update`, `Delete`,
  `ForceDelete` и `Import`).
- **Плоские флаги доступа:** `ReadOnly`, `DisableCreate`, `DisableUpdate`,
  `DisableDelete` на `flint.Resource[T]` и пресет `flint.AuditLogDefaults(res)`
  для таблиц логов.
- **`CollectionActions` на ресурсе:** POST-команды и формы в шапке списка
  ресурса без выбора конкретной строки.
- **`PanelActions` на модуле (`flint.Module.Actions`):** глобальные системные
  команды без CRUD-ресурса (URL строится через `flint.PanelActionURL(ctx, key)`),
  наследуют `Module.DefaultAuthorize`, блокируются в `RolePreview` и
  автоматически записывают событие `panel.action` в `Config.Journal`.

## Редактор команд (`CommandEditor`)

Если бизнес-операция сложна и перед запуском сотрудник должен увидеть расчётный
эффект (например, сколько строк изменится и какие суммы пересчитаются),
используйте двухшаговый режим предпросмотра и подтверждения — подробнее в
[Command editor](../actions-and-data.md).

## Пакетное табличное редактирование (`BatchEdit`)

`BatchEdit` позволяет открыть выбранные записи в единой таблице и отредактировать
разрешённые поля за один проход:

- Учитываются `AuthorizeFields` и `AuthorizeRecordFields` для каждой строки и
  каждой колонки отдельно.
- Предпросмотр показывает только доступные для чтения и изменения поля.
  `BeforeSave` может выполниться при предпросмотре и повторно при записи.
  Обработчик должен давать одинаковый результат для одних и тех же данных.
  Подтверждение учитывает все изменённые им столбцы, включая отсутствующие
  в редакторе. Если при записи значения отличаются, вся операция откатывается.
  После обновления приложения или изменения обработчика повторите предпросмотр.
  Внешние действия выполняйте после фиксации транзакции.
- При конфликте ревизий (`409`) таблица показывает конфликтную строку с
  актуальным значением сервера и сохраняет черновики остальных строк.
- На кастомных страницах дескриптор формируется через `flint.DescribeBatchEdit`
  и рендерится компонентом `BatchEditor`.

## Импорт и экспорт CSV / XLSX

Задайте `Export: operations.Export[Order]()` и `Import: operations.Import[Order]()` на
ресурсе `flint.Resource[T]` (а для больших выгрузок и загрузок подключите
модуль `operations.Module(...)` поверх очередей Laravel Go):

- **Экспорт:** выгружает только отфильтрованные строки в пределах `Scope` и
  только видимые поля с учётом `AuthorizeFields`. При скачивании из фоновых
  операций (`panel.Operations().OpenExport`) права проверяются повторно на
  основной БД.
- **Двухфазный импорт:**
  1. **Предпросмотр (Preview):** сотрудник сопоставляет колонки CSV/XLSX с
     разрешёнными полями, сервер валидирует строки и строит подписанный план.
  2. **Применение (Apply):** подтверждённый план применяется атомарно внутри
     транзакции; повторный запрос с тем же ключом идемпотентности безопасен.

### Производительность импорта

В [каталоге Starter](../../examples/starter/bootstrap/catalog.go) `MatchBy` ищет
товар по продавцу и SKU, а `Unique("name")` проверяет название. Каждое поле
в `Unique("name", "code")` уникально само по себе. Для составного ключа
используйте `MatchBy` и соответствующий индекс БД.

Flint разбирает файл порциями до 64 строк. Для каждого поля `Unique` он
собирает различные значения и ищет совпадения через `WHERE IN` по 512
значений за запрос. При создании и обновлении Flint берёт значение после
`BeforeSave` и для поиска в БД, и для проверки повторов внутри файла.
Если обработчик очистил поле, для `NULL` используется отдельное условие
`IS NULL`. Добавьте индексы для поиска и ограничения
уникальности в БД для защиты от одновременной записи.

Go проверяет доступ к найденной записи и конкретному полю. Закрытая
посторонняя запись не мешает импорту. При обновлении можно оставить
собственное значение. В SQLite, PostgreSQL, MySQL и MariaDB Flint сравнивает
текстовые значения внутри файла по правилам колонки, включая `citext` в
PostgreSQL. С другими драйверами проверяется точное совпадение значений
после разбора файла.

Если совпадение недоступно, отказ может раскрыть сам факт существования
значения. Когда и он конфиденциален, запретите импорт через
`Import.Authorize` или скройте поле на весь запрос через `AuthorizeFields`.
Эти проверки работают до поиска совпадений.

Через `UniqueScope` хост добавляет условия только для проверки уникальности.
Через `UniqueResolver` он заменяет поиск обращением к своему репозиторию или
внешнему индексу. Можно подключить один обработчик или оба. Здесь `res` имеет тип
`flint.Resource[Product]`. Для него включён импорт и задан уникальный
индекс по `(company_id, name)`. Функции `companyID` и `index.CandidateIDs`
предоставляет хост.

```go
res.Import.Unique("name").UniqueScope(
    func(ctx context.Context, q *model.Builder[Product]) *model.Builder[Product] {
        return q.WhereEq("company_id", companyID(ctx))
    },
)

res.Import.UniqueResolver(func(ctx context.Context, key string, values []any) ([]string, error) {
    return index.CandidateIDs(ctx, companyID(ctx), key, values)
})
```

Обработчик получает публичный ключ поля и разные значения типа `string`,
`int64` или `bool`. Для `NULL` приходит отдельный набор `[]any{nil}`.
Верните все ID кандидатов в каноническом строковом виде. Если совпадений
нет, верните пустой список. При неполном результате верните ошибку.
Flint загружает эти ID с учётом `Resource.Scope` и `UniqueScope`, проверяет
права и сравнивает актуальные значения. Устаревший индекс может пропустить
конфликт. При работе с БД используйте переданный контекст транзакции.

Предпросмотр и применение вызывают поиск заново. Обработчик должен
допускать повторы. При повторном запросе сохранённого результата Flint
проверяет доступ к записанным ID и полям без нового поиска дубликатов.
Оба обработчика сохраняют правила `MatchBy` и проверки повторов внутри файла.

## Аудит-история и откат версий (`history.For`)

Опция `History: history.For[Order]()` на ресурсе ведёт журнал изменений
записей (включая изменения pivot-полей и действия), скрывает в сравнениях версий поля,
недоступные по `AuthorizeFields`, и позволяет:

- Просматривать хронологию изменений с курсорной пагинацией (`panel.History().Read`).
- Сравнивать любые две версии записи (`panel.History().Compare`).
- Предварительно просмотреть и выполнить безопасный откат разрешённых полей с
  проверкой текущей ревизии (`panel.History().PreviewRestore`).

Подробные примеры настройки см. в [Record and bulk actions](../actions-and-data.md),
[Batch editing](../actions-and-data.md), [Import](../actions-and-data.md),
[Export](../actions-and-data.md) и [History and audit log](../actions-and-data.md).
