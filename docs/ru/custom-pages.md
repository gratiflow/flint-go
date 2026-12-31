# Кастомные страницы, поля, виджеты и Vite HMR

Когда встроенных экранов (Info, Grid, Form, CRUD) недостаточно, вы можете
добавить собственные React или Vue страницы, редакторы полей и виджеты дашборда
— сохраняя общую оболочку, навигацию, права доступа и хлебные крошки Flint.

## 1. Инициализация клиентского каталога

Создайте готовый клиентский каталог с настроенным `vite.config.ts` и `tsconfig.json`:

```sh
go run . flint:install --client=react --ui
cd flint-ui/react
npm install
npm run dev
```

Для Vue замените `react` на `vue`. В `flint.Config` укажите:

- Для локальной разработки (`APP_ENV=local`): `Vite: vite.New("flint-ui/react")` —
  Flint обнаружит `hot`-файл запущенного `npm run dev` и подключит настоящий
  Vite HMR с мгновенным обновлением React/Vue компонентов (даже если `dist/`
  ещё не собирался).
- Для продакшена: `ClientFS: os.DirFS("flint-ui/react/dist")` (или `embed.FS`).
  В продакшене HMR полностью отключён, и сервер проверяет SHA-256 целостность
  всех ассетов по `flint-manifest.json`.

## 2. Автоматическое обнаружение страниц, полей, ячеек и виджетов

Плагин `flintBuild` в `vite.config.ts` автоматически находит компоненты по
каталогам и перезагружает виртуальные модули при добавлении новых файлов в `dev`:

```ts
import { defineConfig } from 'vite'
import { flintBuild } from '@gratiflow/flint-react/build'

export default defineConfig(() => flintBuild('react', {
  pagesDir: './pages',     // pages/Analytics.tsx -> "Analytics"
  fieldsDir: './fields',   // fields/StockCodeField.tsx -> "app.field.stock-code"
  widgetsDir: './widgets', // widgets/RevenueWidget.tsx -> "app.widget.revenue"
  cellsDir: './cells',     // cells/StatusCell.tsx -> "app.cell.status"
}))
```

Для Vue замените `'react'` на `'vue'` и импортируйте `flintBuild` из
`@gratiflow/flint-vue/build`. Поддерживаются и явные карты (`pages`, `fields`,
`cells`, `slots`) для нестандартных идентификаторов и путей.

## 3. Генерация через Artisan CLI

Команды CLI создают одновременно Go-регистрацию и React/Vue-компонент:

```sh
go run . flint:make:page Analytics --auth=host --client=both
go run . flint:make:field StockCode --client=both
go run . flint:make:cell StatusBadge --client=both
go run . flint:make:widget Revenue --auth=rbac --client=both
```

## 4. Go-объявление кастомной страницы (`Page` и `PageWith`)

Используйте `flint.PageWith[T]` для строго типизированного загрузчика данных
(или `flint.Page` с `Load: func(*web.Request) (any, error)`):

```go
type AnalyticsData struct {
    Daily      []int  `json:"daily"`
    MetricsURL string `json:"metricsUrl"`
}

func AnalyticsPage(authorize func(*web.Request) error) flint.Module {
    return flint.PageWith(flint.PageOptions{
        ID:        "app.analytics",
        Path:      "/analytics",
        Component: "Analytics",
        Title:     "Аналитика",
        Icon:      "dashboard",
        Authorize: authorize,
    }, func(r *web.Request) (AnalyticsData, error) {
        return AnalyticsData{
            Daily:      loadVisits(r.Context()),
            MetricsURL: flint.PanelURL(r, "/analytics/metrics"),
        }, nil
    })
}
```

### Компонент страницы в React и Vue

Ниже приведены компилируемые примеры из `testdata/first-login/analytics/`.
Для раскладки и богатых контролов используйте `Columns`, `Stack`,
`DescriptionList`, `Card`, `FieldRenderer`, `panelRequest`, `notify` (с кнопкой
**Undo**) и `registerSearchCommands` для добавления команд в палитру `Cmd/Ctrl+K`.

**React (`pages/Analytics.tsx`):**

<!-- source: testdata/first-login/analytics/Analytics.tsx -->
```tsx
import type { PageProps } from '@gratiflow/flint-react'

type Counts = { daily: number[], metricsUrl: string }

export default function Analytics({ page, data }: PageProps<Counts>) {
  return <>
    <h1>{page.title}</h1>
    <ol aria-label="Daily visits">
      {data.daily.map((count, day) => <li key={day}>{count}</li>)}
    </ol>
  </>
}
```

**Vue (`pages/Analytics.vue`):**

<!-- source: testdata/first-login/analytics/Analytics.vue -->
```vue
<script setup lang="ts">
import type { PageProps } from '@gratiflow/flint-vue'

type Counts = { daily: number[], metricsUrl: string }
defineProps<PageProps<Counts>>()
</script>

<template>
  <h1>{{ page.title }}</h1>
  <ol aria-label="Daily visits">
    <li v-for="(count, day) in data.daily" :key="day">{{ count }}</li>
  </ol>
</template>
```

Страница с `Title` попадает в боковое меню автоматически; чтобы скрыть её из
навигации (например, детальную страницу), задайте `Hidden: true` и `Parent`.
Для передачи данных в слоты интерфейса (`flint.SlotDashboardBefore`,
`flint.SlotDashboardAfter`, `flint.SlotResourceFormAside` и др.) используйте
`flint.ShareSlot` в поле `Module.Share`.

## Страница заказов на Go

Добавьте `Widgets` в `flint.PageOptions` и оставьте `Component` пустым.
Штатный клиент React или Vue покажет страницу без сборки собственного
интерфейса. Для одного списка достаточно
`dashboard.ResourceList("recent", "Заказы").From("orders")`.
Первый ключ обозначает виджет на странице, второй указывает на ресурс.

Здесь приложение задаёт проверку доступа `canViewOrders`, источник графика и
таблицу перевозчика. Передайте страницу в `flint.New` вместе с ресурсом.
В [примере Starter](https://github.com/gratiflow/flint-go/blob/main/examples/starter/bootstrap/order_desk.go)
ключ ресурса равен `demo-orders`.

```go
const (
    status      crud.Key[string] = "status"
    fulfillment crud.Key[string] = "fulfillment"
)

desk := flint.Page(flint.PageOptions{
    ID: "orders.desk", Path: "/order-desk", Title: "Order desk",
    Authorize: canViewOrders,
    Widgets: []dashboard.Widget{
        dashboard.ResourceList("confirmed", "Confirmed orders").
            Span(6).RequiredFilters(status.Set("confirmed")).From("orders"),
        dashboard.ResourceList("processing", "In progress").
            Span(6).RequiredFilters(status.Set("processing")).
            InitialFilters(fulfillment.Set("delivery")).From("orders"),
        dashboard.Group("totals", "Overview").Columns(2).Items(
            dashboard.Metric("total", "Orders").ForResource("orders").Count(),
            dashboard.Chart("breakdown", "By status").Series(orderChart),
        ),
        flint.GridWidget("late", deliveriesGrid, loadDeliveries),
    },
})
```

По умолчанию страница откроется по адресу `/admin/order-desk`. Каждый видимый
источник загружается независимо. Группа не делает запросов. Ключи должны быть
уникальны на всей странице, включая вложенные группы и команды в заголовках.
Для страницы с обычными загрузчиками Go модули CRUD, Dashboard и Workspace
не нужны. Передайте в `GridWidget` описание `flint.Grid` и функцию
`datagrid.Source[flint.GridRow]`. Она проверяет доступ, отбирает строки и
возвращает нужную страницу. Загрузчик графика принимает `*web.Request` и
возвращает `(dashboard.WidgetChart, error)`.

**Состав очереди.** Сервер учитывает обязательные условия до подсчёта,
разбиения на страницы, экспорта и выполнения команд, включая
`AllAccessibleRows`. Закреплённое значение заменяет значение ресурса по
умолчанию. Запрос с попыткой изменить его отклоняется. При первом открытии
действуют `InitialFilters` и значения ресурса для остальных ключей. После
сброса остаются обязательные условия. При возврате или выборе личного
представления действуют сохранённые параметры. Один ключ нельзя объявить
одновременно обязательным и начальным. Если собственный источник списка не
может гарантировать состав очереди, регистрация завершится ошибкой.
Создание и импорт используют правила ресурса. Фильтры не задают значения
новых записей. Существующие записи должны принадлежать очереди.

**Действия.** Список наследует разрешённые действия. Задайте их порядок через
`RowActions(flint.RowActionRef("invoice"), flint.RowAction[Order](addToTrip))`.
Второе действие доступно только в этом виджете. Для массовых команд укажите
`BulkActions(flint.BulkActionRef("manifest", flint.SelectedRows))` или
отключите их через `WithoutBulkActions()`. Убрать импорт можно вызовом
`WithoutTools(dashboard.ImportTool)`. Команду без выборки, например
`dashboard.ResourceCommand("print", "orders", "labels")`, разместите явно
в `PageOptions.HeaderActions`, в `HeaderActions(...)` списка или в группе.
Она сохраняет область действия ресурса.

**Переходы.** Адрес страницы остаётся коротким. При возврате в той же вкладке
восстанавливаются применённые параметры и позиции списков. Новая ссылка
открывает страницу с начальными настройками. Workspace хранит личные виды
и столбцы отдельно для каждого пользователя, страницы и виджета. После записи
обновляется исходный список. Для замены вывода или обновления соседа
используйте [SDK](sdk.md). Если у приложения свой клиент, перед подключением
страницы обновите сборку. В манифесте нужен экран `Flint/Widgets`.

Starter подключает модуль `orders.desk`, если включены независимая авторизация,
управление доступом и демокаталог. Страница открывается по пути `/order-desk`
внутри панели.
При `FLINT_WORKSPACE=false` страница работает без личных представлений.
Если у приложения уже есть страница по этому адресу, в
`bootstrap.BuildWithModules` уберите модуль `orders.desk` перед регистрацией
своей страницы. Ресурс заказов и его действия останутся доступны.

При независимой авторизации переход из карточки по кнопке «Назад» может
потребовать перезагрузки страницы для проверки сессии. Для такого возврата
Flint использует Navigation API и разовую запись в `sessionStorage`.
В неё входят параметры выборки, число загруженных страниц и позиции
прокрутки. Строки, выделение и черновики туда не попадают. Если браузер
блокирует хранилище или не позволяет определить запись истории, после
проверки сессии списки открываются с начальными настройками.

Сравните одни и те же очереди в [React](../order-desk-react.png)
и [Vue](../order-desk-vue.png).

## Свой список для одного ресурса

Сохраните регистрацию ресурса на Go и имя страницы Inertia `Flint/Resources/Index`.
В параметры `flintBuild('react', …)` добавьте
`pages: { 'Flint/Resources/Index': './ResourceIndex.tsx' }`.
Положите файл рядом с `vite.config.ts`, вне каталога автоматического поиска
страниц. Выбирайте компоновку во время отрисовки. Для остальных ресурсов
вызывайте импортированную страницу напрямую. Повторный поиск по тому же имени
вызовет ваш компонент рекурсивно.

```tsx
import {
  ResourceListPage, ListSearch, ListHeaderActions, ListFilters, ListViews,
  ListTools, ListBulkActions, ListResults, ListTable, ListPagination,
  ListCell, ListRowActions, ListRowSelect, useResourceList, type ResourceListProps,
} from '@gratiflow/flint-react'

export default function ResourceIndex(props: ResourceListProps) {
  if (props.resource.key !== 'demo-orders') return <ResourceListPage {...props} />
  return (
    <ResourceListPage {...props}>
      <header><ListSearch /><ListHeaderActions /></header>
      <aside><ListFilters /></aside>
      <ListViews /><ListTools /><ListBulkActions />
      <ListResults><ListTable /></ListResults>
      <ListPagination />
    </ResourceListPage>
  )
}

function OrderCards() {
  const list = useResourceList()
  return list.rows.map(row => (
    <article key={row.id}>
      <ListRowSelect row={row} />
      <ListCell row={row} field="status" />
      <ListCell row={row} field="total" readOnly />
      <ListRowActions row={row} />
    </article>
  ))
}
```

Чтобы перейти к карточкам, замените `<ListTable />` на `<OrderCards />`.
Оставьте вокруг них `ListResults` для пустого списка, догрузки и пакетной
правки. Страница один раз выводит оболочку, диалоги и слоты до и после
списка. Разместите `ListHeaderActions` там, где нужны слот заголовка,
ссылка создания и команды коллекции. Один вызов `ListFilters` выводит
постоянно открытую форму.

Для Vue укажите `pages: { 'Flint/Resources/Index': './ResourceIndex.vue' }`
в `flintBuild('vue', …)`. Компонент карточек получает контроллер внутри страницы.

```vue
<script setup lang="ts">
import {
  ResourceListPage, ListSearch, ListHeaderActions, ListFilters, ListViews,
  ListTools, ListBulkActions, ListResults, ListPagination, type ResourceListProps,
} from '@gratiflow/flint-vue'
import OrderCards from './OrderCards.vue'

const props = defineProps<ResourceListProps>()
</script>

<template>
  <ResourceListPage v-if="props.resource.key === 'demo-orders'" v-bind="props">
    <header><ListSearch /><ListHeaderActions /></header>
    <aside><ListFilters /></aside>
    <ListViews /><ListTools /><ListBulkActions />
    <ListResults><OrderCards /></ListResults>
    <ListPagination />
  </ResourceListPage>
  <ResourceListPage v-else v-bind="props" />
</template>
```

`OrderCards.vue`

```vue
<script setup lang="ts">
import { ListCell, ListRowSelect, ListRowActions, useResourceList } from '@gratiflow/flint-vue'
const list = useResourceList()
</script>

<template>
  <article v-for="row in list.rows" :key="row.id">
    <ListRowSelect :row="row" />
    <ListCell :row="row" field="status" />
    <ListCell :row="row" field="total" read-only />
    <ListRowActions :row="row" />
  </article>
</template>
```

См. [команды контроллера](sdk.md#компоновка-списка-ресурсов) и
[правила видимости полей](datagrid-advanced.md#карточки-и-доступ-к-полям).

## Защита редактора через useDraftGuard

Для обычного предупреждения о потере правок достаточно `useDraftGuard(active)`.
Чтобы предложить «Сохранить и выйти», передайте функцию, которая один раз
сохранит изменения, покажет ошибки в форме и вернёт `true` только после
подтверждения всей записи сервером. Отметьте сохранённую редакцию чистой,
даже если следующая страница не загрузится. Исходный переход продолжит
Flint. При каждой правке и смене записи увеличивайте номер редакции.

React

```ts
import { useDraftGuard } from '@gratiflow/flint-react'

export function useTitleDraft(dirty: boolean, version: number, save: () => Promise<boolean>) {
  return useDraftGuard(dirty, { revision: () => version, save })
}
```

Vue

```ts
import type { Ref } from 'vue'
import { useDraftGuard } from '@gratiflow/flint-vue'

export function useTitleDraft(dirty: Ref<boolean>, version: Ref<number>, save: () => Promise<boolean>) {
  return useDraftGuard(dirty, { revision: () => version.value, save })
}
```

Сохраните результат в `guard`. Перед закрытием боковой формы вызовите
`if (await guard.requestLeave()) closeDrawer()`. Проверка касается только
этой формы. Родительский черновик остаётся под защитой. Для своего диалога
передайте `beforeLeave: context => decide(context)`. Функция принимает всё
решение для редактора, включая сохранение. В контексте есть `kind`
(`visit`, `history`, `exit` или `local`), а при наличии цели также `url`
и `method`. Верните логическое значение или промис. Только `true` разрешает
выход. Исключение оставляет редактор открытым.

Разрешайте переход через `keep(url, method)`, только когда редактор и его
данные сохранятся на странице. Пока оператор принимает решение, Flint
помнит первую цель. Второй клик или «Назад» не ставит в очередь новую
запись. Смена редакции отменяет устаревшее согласие. При перезагрузке или
закрытии вкладки возможно только системное предупреждение браузера.
Браузер может его скрыть. Асинхронное сохранение в этот момент недоступно.

См. [формы с несколькими черновиками](resource-forms.md), готовые страницы
для [React](../../testdata/first-login/sdk/Desk.tsx) и [Vue](../../testdata/first-login/sdk/Desk.vue).
Обе передают в [panelFetch](sdk.md#panelfetch) адрес и метод от сервера.
При замене маршрута CRUD компонент менять не требуется.

Для проверки выполните `make ui-build` и `make test-first-login` на
зафиксированной в Git версии Flint с Docker и Chromium. Проверка устанавливает
архивы обоих SDK в чистое приложение Laravel Go, помещает компоненты в
`pages/`, а общий `desk.ts` рядом с этим каталогом. При копировании подставляется
импорт SDK для нужного клиента. Сервер возвращает метод и адрес действия
в каждом ответе.

## 5. Проверка перед продакшеном

```sh
npm run typecheck:extensions
npm run build
```

Затем выполните `go run . flint:doctor --strict --json`, чтобы убедиться, что
все зарегистрированные страницы и возможности присутствуют в собранном манифесте.
