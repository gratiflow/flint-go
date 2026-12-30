# Продвинутый DataGrid: пагинация, Workspace, итоги и корзина

Списки ресурсов и автономные таблицы в Flint работают на одном движке DataGrid
в React и Vue. Для больших таблиц, сохранённых представлений, итоговых строк и
управления удалёнными записями предусмотрены отдельные декларативные опции.

## Стратегии пагинации

Настройте поле `Pagination` у `flint.Resource[T]` (по умолчанию используется
постраничная выборка с подсчётом `datagrid.Counted` и размером 25):

```go
Pagination: datagrid.Pagination{
    Style:       datagrid.LoadMore,
    Strategy:    datagrid.Cursor,
    Sizes:       []int{25, 50, 100},
    DefaultSize: 25,
    AutoLoad:    true,
},
```

| Стратегия | Когда выбирать |
| --- | --- |
| `datagrid.Counted` | Нужны точное число записей и пронумерованные страницы (`datagrid.Links`). |
| `datagrid.Simple` | Нужен быстрый переход «Назад / Вперёд» без тяжёлого `COUNT(*)`. |
| `datagrid.Cursor` | Длинные журналы и заказы: стабильная keyset-пагинация без деградации `OFFSET`. |

Для быстрой курсорной выборки убедитесь, что составной индекс БД покрывает
колонки фильтрации и сортировки:

```sh
go run . flint:doctor --index-prefix=orders:organization_id,status,placed,id --json
```

## Карточки и доступ к полям

[Свой список](custom-pages.md#свой-список-для-одного-ресурса) получает те же
разрешённые данные, что и штатная таблица. Перед выводом значения, компонента
приложения или редактора `ListCell` проверяет текущую строку и видимость поля.
Скрытая колонка исчезнет и из карточки, даже если явно указать её ключ.
`HideOnIndex` исключает поле из всех компоновок списка. При запрете чтения
конкретного поля записи ячейка останется пустой. Если запрещено только
изменение, значение останется. Свойство `readOnly` выключает редактор
только в этой ячейке.

Для динамической карточки перебирайте `list.visibleFields` в порядке колонок
оператора. В явной разметке места полей задаёт приложение. Выберите
представление через `list.views.select(id)` или вернитесь к исходному виду
через `list.views.reset()`. Представления из Go работают и без Workspace.
Для личных настроек проверяйте `views.canSave`. Завершите или отмените правку
поля перед сменой компоновки.

`selection.selectLoaded()` отмечает доступные строки среди уже загруженных.
При догрузке сохраняются только доступные отметки, новые строки остаются
без выделения. При смене фильтров или замене обычной страницы выбор
сбрасывается. Состояние показывают `selection.count` и `selection.isSelected(row)`.
У экспорта и пакетной правки свои наборы записей. Для переходов вызывайте
доступные методы `pager.next`, `pager.previous` или `pager.loadMore`. Сервер
задаёт ссылки с курсором и путь возврата с пустой страницы.

### Как вернуть страницу моделей

Сервис приложения может отвечать за отбор доступных записей, фильтры, порядок,
разбиение на страницы и общее количество. Для `flint.Resource[Order]`
с командами над выборкой используйте те же правила в источнике выбора.

```go
orders.Handlers.List = func(ctx context.Context, q resource.Query) (datagrid.Page[Order], error) {
    return service.ListOrders(ctx, q)
}
orders.SelectionSource = service.SelectOrders
```

Flint сверяет полученные ID с доступными записями и добавляет права и ревизии.
Укажите `flint.ResourceSelection()` только при полном совпадении выборки
с правилами ресурса. См. [команды над выборкой](actions-and-data.md).
Свой путь GET и `WithMiddleware` с вызовом `next(r)` сохраняют штатный ответ.
Для `DirectView` нужны права на список и на запись. В отдельном `web.Handler`
приложение отвечает за авторизацию данных и формат ответа. Произвольный JSON,
включая данные `panel.Records().List`, сам по себе не даёт клиенту команд CRUD.

## Клик по строке и `Drawer`

Задайте `Presentation.RowClick` на ресурсе `flint.Resource[T]`:

- `resource.RowClickOff` (по умолчанию) — клик по ячейке не открывает запись.
- `resource.RowClickNavigate` — клик по обычной ячейке открывает страницу
  просмотра/редактирования записи.
- `resource.RowClickDrawer` — клик открывает карточку записи в боковом `Drawer`.

При переопределении `Routes.Show` или `Handlers.Show` ссылка просмотра и клик
по строке в обоих активных режимах открывают заданный маршрут записи. Ссылка
доступна и без полей для локальной карточки.

Клики по чекбоксам, ссылкам и меню действий строки не перехватываются.

## Сохранённые виды и настройки колонок (`flint.Workspace`)

Подключите модуль `flint.Workspace()`, чтобы каждый сотрудник мог сохранять
собственную ширину и порядок колонок, закрепление, плотность, узкий режим
`Summary` и именованные фильтры (сохранённые виды):

<!-- source: testdata/docs/guides/guides.go | func WorkspacePanel -->
```go
func WorkspacePanel(cfg flint.Config, modules ...flint.Module) *flint.Panel {
    all := append([]flint.Module{
        flint.Workspace(flint.WorkspaceOptions{
            DashboardWidths: true,
            Grids:           map[string]string{"sales-report": "reports.sales"},
        }),
    }, modules...)
    return flint.New(cfg, flint.Shell(all...)...)
}
```

Свойства `Workspace` хранятся в привязке к `(Namespace, Subject)` и изолированы
между сотрудниками; в режиме `RolePreview` запись предпочтений отключена.

## Строки итогов (`Table Summaries`)

Добавьте `fields.Summarize(...)` к читаемым числовым или текстовым полям, чтобы
таблица отображала строку итогов `<tfoot>` на десктопе и компактную карточку
итогов на мобильных экранах:

```go
fields.Decimal("total", "Сумма", fields.Sortable(),
    fields.Summarize(resource.SummarySum, resource.SummaryAvg))
```

Поддерживаются агрегаты `resource.SummarySum`, `resource.SummaryAvg`,
`resource.SummaryMin`, `resource.SummaryMax` и `resource.SummaryCount`:

- Все объявленные агрегаты вычисляются одним SQL-запросом по текущему
  авторизованному `Scope` и применённым фильтрам (работают `int64`, `float64`
  и `numeric.Decimal`).
- Колонки, скрытые политикой `AuthorizeFields`, автоматически исключаются из
  строки итогов.
- Для автономных таблиц без SQL передавайте готовые значения в поле
  `flint.Grid.Summaries` (`map[string][]datagrid.SummaryItem`).

## Трёхрежимная корзина (`SoftDelete`) и `ForceDelete`

Включите мягкое удаление на ресурсе, модель которого имеет поле
`DeletedAt *time.Time` (напрямую или через встроенную структуру `SoftDeletes`):

```go
res := flint.Resource[Product]{
    Key:             "products",
    Title:           "Товары",
    SoftDelete:      true,
    ForceDelete:     true,
    BulkForceDelete: true,
    Concurrency:     flint.SnapshotConcurrency(),
    Scope:           flint.AllRows[Product],
    Authorize:       authorizeProduct,
}
```

- **Три режима фильтрации (`filter.deleted`):** `without` (по умолчанию —
  только активные), `with` (активные и удалённые вместе) и `only` (только
  корзина; обратная совместимость с `true` сохранена).
- **Конкурентность:** корзина и восстановление работают с `RevisionColumn`,
  `SnapshotConcurrency()` и `LastWriteWins()`.
- **Окончательное удаление (`ForceDelete`):** разрешается только для записей,
  которые уже находятся в корзине, и проверяет отдельную операцию
  `flint.OpForceDelete` (`resource.ForceDelete`). Активную запись нельзя
  удалить безвозвратно в обход корзины.

Подробные детали раскладки колонок и фильтров — в [DataGrid (EN)](../datagrid-advanced.md)
и [Workspace (EN)](../datagrid-advanced.md).
