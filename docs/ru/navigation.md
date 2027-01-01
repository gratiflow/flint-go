# Меню и хлебные крошки

Боковое меню (`flint.Sidebar()`) и хлебные крошки (`flint.Breadcrumbs()`)
строятся на сервере из тех же деклараций, что и маршруты. Поэтому пользователю
никогда не показываются ссылки на страницы, к которым у него нет доступа.

## Группы и пункты бокового меню

Объявите группу через `flint.MenuGroup(id, title)` в `Module.Navigation`, а
маршрут привяжите цепочкой `.Menu(id, title).Under(groupID).Icon(...)`:

```go
func BillingModule() flint.Module {
    return flint.Module{
        ID: "app.billing",
        Navigation: []flint.Navigation{
            flint.MenuGroup("billing", "Биллинг"),
        },
        Routes: flint.Prefix("/billing",
            flint.GetGrid("/invoices", listInvoices).
                Menu("billing.invoices", "Счета").
                Under("billing").
                Icon("document"),
            flint.GetForm("/invoices/new", newInvoice).
                Child("billing.invoices", "billing.invoices.new", "Новый счёт"),
        ).Can("billing.view"),
    }
}
```

Если у пользователя нет доступа ни к одному пункту внутри группы `billing`, сама
группа автоматически скрывается из сайдбара.

## Скрытые дочерние страницы и кнопка «Назад»

Метод `.Child(parentID, id, title)` регистрирует страницу вне бокового меню, но
внутри иерархии навигации:

- Сервер строит цепочку хлебных крошек от корня панели через `parentID` до
  текущей страницы.
- Встроенные экраны `InfoPage`, `FormPage`, `GridPage` и кастомные страницы
  получают безопасную ссылку возврата через `flint.PanelBack(r)`.
- В сайдбаре активным остаётся родительский раздел `billing.invoices`.

## Локализация заголовков навигации

Если в панели поддерживается несколько языков, передайте переводы через
`flint.Navigation.Titles`:

```go
flint.GetGrid("/invoices", listInvoices).WithNavigation(flint.Navigation{
    ID:     "billing.invoices",
    Parent: "billing",
    Title:  "Invoices",
    Titles: map[string]string{"ru": "Счета"},
    Icon:   "document",
})
```

При пустом `Title` внутри `flint.RenderGrid`, `flint.RenderForm` и `flint.Info`
экран автоматически унаследует локализованный заголовок из `Navigation`.

## Динамические бейджи, поиск по записям и виджеты дашборда

Базовая оболочка `flint.Shell()` включает поиск только по разрешённым
страницам. Чтобы расширить навигацию и стартовый экран, подключите нужные
опциональные модули:

- **Бейджи в сайдбаре (`flint.NavigationBadges`)** — добавляют динамические
  счётчики, текстовые метки и переопределение иконок для видимых пунктов меню
  (для CRUD-ресурсов передавайте ID через `flint.ResourceDestination("orders")`):

```go
badges := flint.NavigationBadges(func(r *web.Request, id string) flint.NavigationBadge {
    if id == flint.ResourceDestination("orders") {
        return flint.NavigationBadge{Icon: "queue", Count: countOpenOrders(r), Tone: "primary"}
    }
    return flint.NavigationBadge{}
})
```

- **Поиск по записям и автообновление бейджей (`flint.RecordNavigation`)** —
  добавляет поиск по записям выбранных ресурсов в палитру команд (`Ctrl/⌘ K`)
  с соблюдением `Scope` и политик, а также периодическое обновление бейджей:

```go
records := flint.RecordNavigation(flint.RecordNavigationOptions{
    Resources:     []string{"products", "orders"},
    BadgeInterval: 60 * time.Second,
})
```

- **Виджеты дашборда (`flint.DashboardWidgets`)** — добавляют карточки метрик,
  графики и быстрые действия на главный экран поверх стандартного списка
  ресурсов:

```go
widgets := flint.DashboardWidgets(
    dashboard.Metric("product-count", "Total products").
        Titles(map[string]string{"ru": "Всего товаров"}).
        ForResource("products").Count(),
    dashboard.Actions("quick-actions", "Quick actions").Items(
        dashboard.Create("products", "Add product",
            dashboard.Labels(map[string]string{"ru": "Добавить товар"})),
        dashboard.Link(flint.ResourceDestination("products"), "All products"),
    ),
)
```

Чтобы открыть записи, которые учитывает метрика, передайте одну выборку
в `CountFrom`. В этом примере у ресурса включён поиск и зарегистрирован
целочисленный фильтр точного совпадения по `category_id`.

```go
selection := flint.ResourceLink("products").Filters(
    crud.Key[string](resource.Search).Set("lamp"),
    crud.Key[int64]("category_id").Set(7),
)
widget := dashboard.Metric("lamps", "Lamps").CountFrom(selection)
```

Заголовок и число образуют одну ссылку. Счётчик учитывает все подходящие
записи, права на список и поля, область видимости и фильтры ресурса по
умолчанию. Ссылка открывает первую страницу с теми же условиями без
подстановки личного представления по умолчанию. При переходе список заново
проверяет данные и права. Если доступ закрыт, метрика скрыта.
Неверный фильтр, пустой аргумент, курсор или номер страницы больше единицы
вызывают ошибку при запуске. Размер страницы и сортировку можно задать
методами `PerPage` и `Sort`. Ресурс уже указан в ссылке, поэтому
`ForResource` для этой метрики не нужен. Если заменяете обработчик списка,
сохраните те же условия выборки и проверки прав. Для
типизированного `Handlers.List` верните точное количество по всей выборке.
При отрицательном `Total` число неизвестно, поэтому Flint скрывает метрику.

Чтобы сохранять избранное, недавние записи и раскладку виджетов между сессиями,
дополнительно подключите `flint.Workspace()`.

### Как показать задачи, требующие внимания

В [примере очередей](../../examples/starter/web/testdata/consumer/attention.go)
ссылки ведут к ошибкам доставки и операциям без подтверждения. У каждого
списка своё право доступа. Передайте одну и ту же ссылку `ResourceLink`
в `Metric(...).CountFrom` и `WidgetItem.Link`. Перед расчётом показателей
проверьте доступ через `link.URL(r)`. Примените к запросу область видимости
и фильтры ресурса. Порог критичности задаёт приложение.

Поле `WidgetItem.Tone` выделяет подпись цветом. Допустимы `neutral`, `info`,
`success`, `warning` и `danger`. Без значения подпись остаётся обычным текстом.
При неизвестном значении виджет покажет ошибку. Укажите важность текстом
вместе с количеством и возрастом задач, чтобы их можно было различить без цвета.

Для полного описания виджета импортируйте `DashboardWidget` из SDK React или
Vue. В его поле `kind` входит `'table'`. Тип `Widget` сохраняет прежний набор
значений для приложений, которые явно обрабатывают каждый вариант.

## Быстрые ссылки в шапке и перенос встроенных разделов

Чтобы закрепить отфильтрованный список или важный раздел в верхней панели,
используйте `Module.HeaderLinks` ([подробнее в английском гайде](../modules-and-slots.md)).

Чтобы перенести встроенную страницу (например, восстановление приглашений или
настройки) в собственную группу меню без дублирования маршрутов и ослабления
прав, добавьте модуль `flint.RelocateNavigation` (используйте типизированные
константы `flint.Icon*`, проверяемые при компиляции панели):

```go
relocate := flint.RelocateNavigation(
    "flint.admin-invitations",
    "billing",
    flint.RelocateOrder(30),
    flint.RelocateIcon(flint.IconMail),
)
```
