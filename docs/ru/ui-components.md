# UI-компоненты, кастомные ячейки, графики и иконки

Компоненты Flint для React 19 и Vue 3.5 используют общие CSS-токены для
светлой и тёмной тем. Автономные компоненты можно подключить без Inertia.
Для блоков списка ресурсов нужна страница Flint.

## Список ресурсов в галерее

Выберите **ListSearch**, откройте полноэкранный пример и найдите `chair`.
В **ListBulkActions** отметьте товар, чтобы увидеть причину запрета на
архивацию. Галерея работает с локальными данными. В **ListTools** можно
проверить, что после ошибки обновления прежние строки остаются на экране.
Кнопка **Back to gallery** возвращает к выбору компонента.

В приложении передайте свойства страницы `Flint/Resources/Index` в
`ResourceListPage` и разместите скопированный блок внутри неё. Примеры
карточек на [React](../../ui/src/shared/examples/ListResults.tsx) и
[Vue](../../ui/src/shared/examples/ListResults.vue) получают строки через
`useResourceList()`. Замените `product` на ключ поля вашего ресурса.

## Команда для выбранных записей в галерее

В галерее выберите **CollectionActionButton**, нажмите **Archive orders**
и введите причину. Кнопка **Рассчитать** останется недоступной, пока
не выбрано ни одного заказа. Галерея не отправляет запросов на выполнение
команды. Чтобы подключить пример на [React](../../ui/src/shared/examples/CollectionActionButton.tsx)
или [Vue](../../ui/src/shared/examples/CollectionActionButton.vue) к своей странице,
передайте в свойстве `list` [описание команды с сервера](actions-and-data.md#выбор-записей-и-расчёт-последствий),
выбранные строки и функцию обновления текущего списка.

## Кастомные ячейки таблиц и карточек (`IndexComponent` / `DisplayComponent`)

Когда стандартного текстового форматирования `fields.DisplayUsing` недостаточно
и нужно отрендерить интерактивный бейдж, прогресс-бар или превью с иконкой,
подключите кастомный компонент отображения на поле:

```go
statusField := fields.Select("status", "Статус", orderStatuses,
    fields.Editable(),
    fields.IndexComponent("app.cell.order-status"),
)
```

- `fields.IndexComponent("app.cell.order-status")` заменяет рендер ячейки
  только в таблице списка (`IndexPage`).
- `fields.DisplayComponent("app.cell.order-status")` заменяет отображение и в
  списке, и на карточке просмотра (`Detail`).
- В клиентском каталоге файлы из `cellsDir: './cells'` обнаруживаются
  автоматически (`cells/OrderStatusCell.tsx` -> `app.cell.order-status`).

## Открытый реестр SVG-иконок

Помимо встроенного набора иконок, вы можете зарегистрировать собственные SVG-пути:

- **На сервере (едино для React и Vue):** передайте карту описаний `flint.IconSpec` в
  `flint.Config{Icons: map[string]flint.IconSpec{"invoice": {ViewBox: "0 0 24 24", Paths: []string{"M6 3h9l4 4v14H6z"}}}}`.
- **На клиенте:** вызовите `registerIcons({ invoice: { viewBox: '0 0 24 24', paths: ['M6 3h9l4 4v14H6z'] } })`
  из `@gratiflow/flint-react` или `@gratiflow/flint-vue` (либо из
  `-components/ui`).

## Графики `<Chart>`, карточки `<MetricCard>` и базовые примитивы

В ядро SDK и автономный subpath `./ui` входят компоненты без тяжёлых внешних
графических библиотек:

- **`<Chart>`** — интерактивные SVG-графики типов `line`, `bar`, `area` и
  `donut` с мульти-сериями, тултипами, легендой и автоматической поддержкой
  светлой/тёмной темы.
- **`<MetricCard>`** — KPI-карточка со значением, дельтой, тоном и иконкой.
  В Go-пакете `github.com/gratiflow/flint-go/dashboard` доступны декларативные
  агрегаты моделей `CountModel`, `SumModel`, `AvgModel`, `TrendCount` и
  `TrendSum` с периодами `Last7Days`, `Last30Days`, `Last90Days`, `ThisMonth`
  и бакетами `LastNDays`, `LastNWeeks`, `LastNMonths` (требуют явный `scope`),
  а также табличный виджет `dashboard.Table(key, title)` с колонками, бейджами и
  авторизованными ссылками.
- **`<MediaPreview />` и `useTusUpload`** — публичный просмотрщик `image`,
  `audio`, `video` и `pdf` с повтором при ошибке и `onRefreshSrc` (подключён и в
  штатный CRUD с `Preview: "pdf" | "audio"`), а также хук/композабл `useTusUpload`
  для кастомных страниц возобновляемой загрузки TUS.
- **Примитивы раскладки:** `Columns` (адаптивная сетка 1–4 колонки), `Stack` и
  `DescriptionList`.
- **Интерактивные примитивы и оверлеи:** `Card`, Top-Layer `Popover` /
  `DropdownMenu` (на нативном HTML `popover` с CSS Anchor Positioning и
  автопереворотом у края экрана), `EmptyState`, `Skeleton`, `Alert`, `Badge`,
  `Button`, `Drawer`, `Modal`, `Panel`, `Tabs`, `Tooltip`, `ChoicePicker`,
  `TreePicker`, `Rating`.
- **Редакторы для кастомных страниц (в основном SDK):** `FieldRenderer`,
  `MarkdownEditor`, `CodeEditor`, `ColorField`, `TagsField`, `KeyValueField`,
  `JSONRepeaterField` (с перетаскиванием строк и клавиатурным перемещением).
- **Уведомления с Undo, подтверждения и команды `Cmd+K`:** `notify({ type, message, action })`
  поддерживает кнопку отмены действия прямо в тосте, `confirmAction(...)`
  открывает диалог подтверждения, а `registerSearchCommands(...)` добавляет
  пользовательские команды в палитру поиска.

## Использование компонентов вне админки

Выберите пакет для своего фреймворка. Автономным компонентам не нужна
Inertia. Выполните команду в каталоге с `package.json` вашего приложения.

### React

```sh
npm install --save-exact @gratiflow/flint-react-components@1.0.0-rc.6
```

<!-- source: testdata/docs/ui/DraftList.tsx -->
```tsx
import { useState } from 'react'
import { DataGrid } from '@gratiflow/flint-react-components/datagrid'
import { Form, type FormField } from '@gratiflow/flint-react-components/form'

const fields: FormField[] = [{ key: 'title', label: 'Post title', kind: 'text' }]
const columns = [{ key: 'title', label: 'Drafts' }]

export default function DraftList() {
  const [titles, setTitles] = useState(['A weekend by the coast'])
  const [title, setTitle] = useState('')
  const [error, setError] = useState('')
  const rows = titles.map((title, id) => ({ id: String(id), values: { title } }))

  function add() {
    if (!title.trim()) {
      setError('Enter a title.')
      return
    }
    setTitles([...titles, title.trim()])
    setTitle('')
    setError('')
  }

  return <>
    <Form fields={fields} values={{ title }} errors={{ title: error }}
      onChange={(_, value) => setTitle(String(value))} onSubmit={add}>
      <button type="submit">Add draft</button>
    </Form>
    <DataGrid columns={columns} rows={rows} emptyLabel="No drafts" />
  </>
}
```

### Vue

```sh
npm install --save-exact @gratiflow/flint-vue-components@1.0.0-rc.6
```

<!-- source: testdata/docs/ui/DraftList.vue -->
```vue
<script setup lang="ts">
import { computed, ref } from 'vue'
import { DataGrid } from '@gratiflow/flint-vue-components/datagrid'
import { Form, type FormField } from '@gratiflow/flint-vue-components/form'

const fields: FormField[] = [{ key: 'title', label: 'Post title', kind: 'text' }]
const columns = [{ key: 'title', label: 'Drafts' }]
const titles = ref(['A weekend by the coast'])
const title = ref('')
const error = ref('')
const rows = computed(() => titles.value.map((title, id) => ({
  id: String(id), values: { title },
})))

function add() {
  if (!title.value.trim()) {
    error.value = 'Enter a title.'
    return
  }
  titles.value.push(title.value.trim())
  title.value = ''
  error.value = ''
}
</script>

<template>
  <Form :fields="fields" :values="{ title }" :errors="{ title: error }"
    @change="(_, value) => title = String(value)" @submit="add">
    <button type="submit">Add draft</button>
  </Form>
  <DataGrid :columns="columns" :rows="rows" empty-label="No drafts" />
</template>
```

Попробовать каждый компонент интерактивно и скопировать готовый код React/Vue
можно в [галерее компонентов](../ui-components.md) (или в стартере на
`/admin/ui-gallery` в демо-стартере).

### Как заменить одно поле, ячейку или кнопку по ключу

Сохраните существующие `formProps` и `gridProps` вместе с обработчиками
изменения, отправки формы и команды. В примере форма содержит поле `title`,
таблица — колонку `status`, а строки, для которых доступна команда, — действие
`finish`. Остальные элементы сохраняют обычный вид. Уберите карты функций,
чтобы вернуть стандартный вывод для всех ключей.

**React**

```tsx
<Form {...formProps} fieldRenderers={{
  title: ({ attrs, field, edit }) => <input {...attrs} type="search" value={field.value}
    onChange={event => edit(event.currentTarget)} />,
}} />
<DataGrid {...gridProps}
  cellRenderers={{ status: ({ row }) => <strong>{String(row.values.status)}</strong> }}
  actionRenderers={{ finish: ({ attrs }) => <button {...attrs}>Complete task</button> }} />
```

**Vue**

```vue
<script setup lang="ts">
import { h } from 'vue'
import { Form } from '@gratiflow/flint-vue-components/form'
import { DataGrid } from '@gratiflow/flint-vue-components/datagrid'
</script>

<template>
  <Form v-bind="formProps" :field-renderers="{
    title: ({ attrs, field, edit }) => h('input', { ...attrs, type: 'search', value: field.value,
      onInput: (event: Event) => edit(event.currentTarget as HTMLInputElement) }),
  }" />
  <DataGrid v-bind="gridProps"
    :cell-renderers="{ status: ({ row }) => h('strong', String(row.values.status)) }"
    :action-renderers="{ finish: ({ attrs }) => h('button', attrs, 'Complete task') }" />
</template>
```

- `Form` и `SelectionForm` выводят подпись, подсказку, счётчик и ошибку.
  Передайте `attrs` элементу, который получает фокус, чтобы связать его с
  подписью и ошибкой. Для текстового ввода вызывайте `edit(input)`, чтобы
  сохранить строгий лимит длины. Для других элементов используйте
  `change(value)`, например `change(!field.checked)` для флажка.
- Для указанных колонок `cellRenderers` имеет приоритет над `renderCell`
  в React и слотом `cell` в Vue в таблице и в сводке.
- `actionRenderers` работает внутри штатного списка команд. Сохраните
  `onAction` и передайте `attrs` обычной кнопке для управления с клавиатуры,
  блокировки и подсказки. Нажатие кнопки не открывает строку. Если передать
  `renderActions` или слот `actions`, они заменят весь список.

Отдельное приложение в `ui/tools/renderer-host/` использует публичные типы
`FieldRenderers` и `GridRenderers` из `/form` и `/datagrid`. Чтобы проверить
оба установленных пакета в браузере, укажите в `FLINT_API_BASE` коммит для
сравнения и выполните `make test-api-consumers`.
