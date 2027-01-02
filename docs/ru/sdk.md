# Клиентский SDK и автономные компоненты

В RC.6 опубликованы пять npm-пакетов. Выберите SDK панели или автономные
компоненты для своего фреймворка. Адаптер диктовки подключается отдельно.
Четыре пакета интерфейса содержат ESM, `.d.ts` и CSS. Для их использования
не нужны исходники `.tsx` или `.vue` и параметр `allowImportingTsExtensions`.

| Пакет | Назначение |
| --- | --- |
| `@gratiflow/flint-react` | Полный SDK для кастомного React 19 клиента панели |
| `@gratiflow/flint-vue` | Полный SDK для кастомного Vue 3.5 клиента панели (100% паритет с React) |
| `@gratiflow/flint-react-components` | Автономные UI-примитивы, DataGrid и Form для обычных React-приложений без Inertia |
| `@gratiflow/flint-vue-components` | Автономные UI-примитивы, DataGrid и Form для обычных Vue-приложений без Inertia |
| `@gratiflow/flint-speech` | [Диктовка на устройстве](#как-включить-диктовку-на-устройстве) для собственных клиентов React и Vue |

Peer-зависимости открыты по SemVer: `vite: ^8.0.0`, `react: ^18.2.0 || ^19.0.0`,
`vue: ^3.5.0`.

## Точки входа основных SDK

Оба пакета `@gratiflow/flint-react` и `@gratiflow/flint-vue` предоставляют
следующие точки входа:

- Корневой экспорт `.`: компоненты панели (`Shell`, `ProfileForm`,
  `GalleryEditor`, `BatchEditor`, `SectionEditor`, `TreePicker`, `MediaPreview`),
  хуки/композаблы (`useWriteState`, `useSectionEditor`, `useCommandEditor`,
  `useDraftGuard`, `useLocale`, `usePanelRequest`, `useTusUpload`),
  `FieldRenderer`, богатые редакторы, запросы, уведомления и контракты.
- `@gratiflow/flint-react/controllers` (или `vue`): фабрики контроллеров без
  привязки к фреймворку (`createWriteState`, `createSectionEditorState`,
  `createCommandEditorState`, `createBatchEditor`, `createGalleryEditor`,
  `createProfileForm`, `createTreePicker`), функции для запросов, записи
  и управления фокусом
  (`claimPendingWrite`, `classifyRequestOutcome`, `classifyWriteReply`,
  `hasOverlappingWrite`, `pendingWritesSnapshot`, `subscribePendingWrites`,
  `focusFirstInvalid`, `restoreFocus`) и чистые вспомогательные функции
  (`batchEditRowLabel`, `formatBatchValue`, `diffProfileValues`, `formatProfileValue`,
  `groupProfileFields`, `buildVisibleTreeRows`, `selectedTreeIds`).
- `@gratiflow/flint-react/form` (или `vue`): контролируемая `Form`.
- `@gratiflow/flint-react/datagrid` (или `vue`): презентационный рендерер `DataGrid`.
- `@gratiflow/flint-react/build` (или `vue`): Vite-плагин `flintBuild`.

В `useCommandEditor` и `createCommandEditorState` можно
[проверить результат команды при потере ответа](actions-and-data.md#как-проверить-результат-и-повторить-команду).
Функция приложения `lookup` получает `CommandAttemptRef` и сигнал отмены
и сообщает статус `CommandLookupStatus` без повторного выполнения команды.

### Как показать секрет один раз

В React и Vue импортируйте [`OneTimeSecret` и `useOneTimeSecret`](../custom-pages.md#show-a-secret-once)
из корня SDK, а `createOneTimeSecret` из `./controllers`. Выберите готовые
подписи через `kind?: 'api' | 'mcp' | 'service'` или задайте `title`, `hint`,
`copyLabel`, `copiedLabel`, `fallbackLabel`, `closeLabel`, `revealLabel`,
`hideLabel` и `expiredMessage`. Компонент сообщает об успешном копировании
или предлагает скопировать вручную. Включите `concealable` и
`defaultConcealed`, чтобы скрыть секрет сразу. Пока он скрыт, его нет
ни в тексте, ни в атрибутах DOM. Таймер `expiresInMs` очищает секрет,
а `focusReturn` возвращает фокус после повторной отрисовки кнопки.

До запроса получите одноразовый идентификатор через `begin()` и передайте
его в `reveal(token, ticket)`. Счётчик `generation` растёт с каждым новым
запросом и при очистке, поэтому запоздалые ответы отклоняются. Секрет
сразу удаляется при закрытии, при событиях `navigate`, `popstate`, `pagehide`
и когда Flint отправляет `new CustomEvent('flint:history-change')`. То же
происходит при смене `scope`, `target` или `owner`, при `authorized: false`
и при обнаружении смены привязки сессии. Метод `toJSON()` исключает токен
из снимка. Не записывайте секрет в черновики, свойства страницы, снимки,
хранилища, историю и диагностические отчёты.

## Как добавить инструмент к текстовому полю

Штатное поле сохраняет валидацию, историю и экспорт. Отметьте доступное
для чтения и записи поле `Text` или `Textarea` в форме ресурса или в
`FormAction` одной записи. При переносе поля в действие укажите инструмент
повторно.

```go
description := fields.Textarea("description", "Описание",
    fields.Editable(), fields.TextTool("dictation"),
)
comment := fields.ForAction(description, fields.TextTool("dictation"))
```

Имя должно соответствовать выражению `^[a-z][a-z0-9-]{0,63}$`. Зарегистрируйте
компонент в `FlintExtension.slots` под ключом `flint.text-tool.<id>`. Если
слота нет или клиент старой версии, останется ручной ввод. Инструмент
несовместим с паролями, загрузками, slug, полями выбора и собственными
редакторами. Массовые операции, гостевые страницы, повторители и отдельные
компоненты форм такие слоты не показывают.

SDK экспортирует тип `TextToolProps` с `label`, `locale` и `begin()`. Вызовите
`begin()` по действию пользователя. Если поле недоступно, метод вернёт
`null`. В остальных случаях остановите работу по событию `abort` у `signal`.
Для отмены вызовите `cancel()`, а после подтверждения — `insert(text)`.
Текст заменит исходное выделение или попадёт в конец, если поле ещё не
получало фокус. При `empty` или `limit` результат можно исправить. При
`stale` его нужно отбросить. После `applied` пользователь сохраняет форму
как обычно. Подключайте только доверенные расширения.

Если сервер сообщил, что поле доступно только для чтения, редактор ресурса
сохранит черновик и скроет инструмент у этого поля. Если сервер уже не может
назвать поле, редактор скроет все текстовые инструменты до повторного
открытия формы.

### Как включить диктовку на устройстве

Установите адаптер диктовки в свой клиент React или Vue. Для RC.6
зафиксируйте версию `1.0.0-rc.6` у SDK и адаптера.
В готовые клиенты диктовка не входит.

```sh
npm install --save-exact @gratiflow/flint-speech@1.0.0-rc.6
```

[Зарегистрируйте слот](../../ui/speech/README.md#register-the-slot).
Для Vue используйте `/vue`, `@gratiflow/flint-vue/build` и `flintBuild('vue', …)`.
Сохраните существующие параметры поиска компонентов и другие расширения.

```ts
// Dictation.ts
import { createDictation } from '@gratiflow/flint-speech/react'

export default createDictation({
  baseURL: '/static/speech',
  cachePrefix: 'office-speech:',
  languages: ['en', 'ru', 'uk'],
})
```

```ts
// vite.config.ts
import { fileURLToPath } from 'node:url'
import { flintBuild } from '@gratiflow/flint-react/build'
import { speechExtension, withSpeech } from '@gratiflow/flint-speech/build'

const component = fileURLToPath(new URL('./Dictation.ts', import.meta.url))
export default flintBuild('react', {
  extensions: [speechExtension(component)],
}).then(withSpeech)
```

После установки зависимости Speech выполните
`npx --no-install gratiflow-speech-prepare ./static/speech`. Раздавайте
подготовленные файлы и лицензии по адресу `/static/speech` независимо от
префикса панели. Для файлов `.gz` отключите HTTP-кодирование gzip.
Задайте уникальный префикс кеша для каждого приложения и используйте
защищённое соединение для доступа к микрофону. Пересоберите клиент.
Благодаря `withSpeech` движок загружается отдельно при первом обращении.
Установка TinyASR занимает около 36 МБ и требует подтверждения. Запись
запускается отдельной кнопкой. Аудио и предварительный текст остаются
на устройстве. После вставки обычные правила формы могут запустить
валидацию и запросы для пересчёта зависимых полей.

## Перевод клиентских расширений

Импортируйте `registerMessages` из основного пакета. Для Vue укажите
`@gratiflow/flint-vue` с теми же аргументами.

```ts
import { registerMessages } from '@gratiflow/flint-react'

registerMessages('ru', { 'Review queue': 'Очередь проверки' })
```

При запуске клиента Flint применяет регистрации SDK до серверного словаря.
Для одного и того же языка повторный вызов после старта может переопределить
общую подпись. У подписи конкретного элемента остаётся приоритет.
При смене языка клиент заменяет серверный словарь для новой версии настроек,
даже если он пуст. Регистрации SDK сохраняются.

Для [серверных подписей и гостевых форм](fields-and-files.md) используйте
настройки Go или каталоги Laravel. Из Laravel в клиентский словарь попадают
только известные ключи интерфейса. Пересоберите собственный клиент, чтобы
заголовки виджетов и варианты фильтра меняли язык без перезагрузки.
Старые клиенты продолжат получать обычную строку подписи.

## Компоновка списка ресурсов

Для обычного CRUD достаточно зарегистрировать модель, поля и политику на Go.
Готовый клиент отобразит список. Чтобы перенести поиск или показать один
ресурс карточками, соберите клиент с [переопределением страницы списка](custom-pages.md#свой-список-для-одного-ресурса).
Импортируйте компоненты из корня `@gratiflow/flint-react` или `@gratiflow/flint-vue`.

| Задача | Компоненты |
| --- | --- |
| Страница и действия заголовка | `ResourceListPage`, `ListHeaderActions` |
| Поиск и фильтры | `ListSearch`, `ListFilters` |
| Представления, колонки, обновление, импорт и экспорт | `ListViews`, `ListTools` |
| Действия над отмеченными записями | `ListBulkActions` |
| Результаты и навигация | `ListResults`, `ListTable`, `ListPagination` |
| Карточки | `ListRowSelect`, `ListCell`, `ListRowActions` |

В `ResourceListProps` поле `resource` находится на верхнем уровне. Для своих
страниц с `data` используйте `PageProps<T>`. Разместите на странице один
`ResourceListPage`. Все его потомки получают через `useResourceList()` один
контроллер без повторной загрузки данных. В React читайте его при каждой
отрисовке, в Vue обращайтесь к свойствам реактивного объекта.

Контроллер возвращает `rows`, `visibleFields`, `query`, `pager`, `views`,
`selection`, `busy`, `needsRefresh` и `error`. Он поддерживает `search(term)`,
`applyFilters(values)`, `clearFilters()`, `sortBy(key)`, `open(row)` и `refresh()`.
Храните ввод отдельно, пока сервер не вернёт применённый запрос. Объект
фильтров заменяет условия по публичным ключам и сохраняет поиск. Для нескольких
вариантов передайте массив строк, для диапазона — `{ from: 0, to: 100 }`.
Чтобы убрать условие, пропустите ключ. Явное `false` и точное совпадение
с пустой строкой для текстового поля остаются условиями отбора.

Пока `editingCell` равен `true`, отключите переключение между таблицей
и карточками. При локальной смене разметки редактор исчезнет без перехода
на другую страницу и без предупреждения о несохранённом вводе.

Именованные команды сохраняют ключ из Go. У встроенных есть префикс,
например `builtin:view`, `builtin:edit`, `builtin:batchEdit` и `builtin:update:approve`
для массового обновления с ключом `approve`.
Для своей кнопки найдите команду по `key` в `rowActions(row)`, `bulkActions`
или `collectionActions`. Покажите переведённую подпись `label`, учитывайте
`disabled` и `reason`, вызывайте `run()` при нажатии. У команды перехода
может быть `href`. После смены выделения или страницы получите команды
заново.

Для своей кнопки редактирования вызывайте `command.run(event.currentTarget)`.
Flint откроет страницу, диалог или боковую панель согласно настройке ресурса.
Задайте кнопке постоянный HTML-атрибут `id` на основе идентификатора записи.
После закрытия диалога или боковой панели Flint вернёт фокус на эту кнопку,
если она по-прежнему видна в списке и доступна для нажатия.

Flint отвечает за подтверждение, расчёт плана, конфликт ревизий
и обновление. Если запись прошла, а чтение завершилось ошибкой, повторяйте
только чтение.

## Как расширить страницу с виджетами

Сначала соберите [страницу заказов на Go](custom-pages.md). Для связи очередей
задайте свой `Component` и передайте исходные свойства страницы в `WidgetPage`.
Импортируйте компонент и типы из `@gratiflow/flint-react` или
`@gratiflow/flint-vue`. Независимым спискам обработчик не нужен.

```ts
const overrides = { processing: ProcessingCards }

function afterCommit(event: WidgetCommit, page: WidgetPageController) {
  if (event.widgetKey === 'confirmed') return page.refresh('processing')
}
```

В React передайте `onCommitted={afterCommit}` и
`overrides={overrides}`. В Vue используйте
`:on-committed="afterCommit"` и `:overrides="overrides"`.
Внутри замены доступны ближайший список через `useResourceList()` и блоки
`ListSearch`, `ListResults`, `ListCell` и `ListPagination`. Встроенный
`ResourceList` управляет этим списком без второй оболочки страницы.
См. исполняемые примеры для [React](https://github.com/gratiflow/flint-go/blob/main/testdata/first-login/sdk/OrderDesk.tsx)
и [Vue](https://github.com/gratiflow/flint-go/blob/main/testdata/first-login/sdk/OrderDesk.vue).

Обработчик получает ключи виджета и действия один раз после подтверждённого
изменения. В собственном обработчике Go указывайте `Committed: true` только
после успешной записи. Предпросмотр, постановка в очередь, отсутствие изменений,
ошибка или неизвестный исход не вызывают уведомления. Если чтение не удалось,
можно повторить его без повторной команды. Вызов `useWidgetPage().refresh(key)`
обновляет блок на текущей странице. Для неизвестного ключа он возвращает
ошибку. Если вкладка скрыта или виджет редактируют, запросы на обновление
объединяются в один. Он выполнится, когда вкладка снова будет видна и правка
завершится. Повторное чтение после записи также может обновить виджет.

## Счётчики в виджете или слоте

Импортируйте `useNotificationSummary` и `useOperationSummary` из корня SDK
React или Vue. Вызывайте их в дочернем компоненте `Shell`, например в слоте,
который заменяет штатный индикатор. У каждого модуля один цикл опроса на
все подписанные компоненты. Для счётчика уведомлений не загружается лента.

```tsx
import { useNotificationSummary } from '@gratiflow/flint-react'

export function InboxLink() {
  const inbox = useNotificationSummary()
  return inbox && <a href={inbox.url}>Уведомления · непрочитанных {inbox.unread}</a>
}
```

```vue
<script setup lang="ts">
import { useOperationSummary } from '@gratiflow/flint-vue'
const jobs = useOperationSummary()
</script>

<template>
  <a v-if="jobs" :href="jobs.url">Операции · активных {{ jobs.active }} · непрочитанных {{ jobs.unread }}</a>
</template>
```

Оба клиента возвращают доступные только для чтения счётчики и ссылку на
страницу панели. Во Vue это вычисляемая ссылка, в скрипте читайте её через
`.value`. Ноль означает, что записей соответствующего типа нет. Вне `Shell`,
при недоступном модуле или отказе в доступе значение равно `null`. Внешний
вид и обработку кликов определяет компонент. После события в приложении
обновить счётчик уведомлений можно вызовом `refreshNotificationCenter()`.
Если один из модулей получил ответ 401, оба индикатора возвращают `null`
до полной перезагрузки страницы. При переходе назад в браузере старые
счётчики не появятся.

## Как проверить запись, оставаясь в списке

В [примере модерации](../../examples/starter/web/testdata/consumer/pages/README.md)
кнопка просмотра открывает `Drawer`. На вкладках `Tabs` видны текст отзыва,
автор и вложения. Escape возвращает фокус на строку, сохраняя фильтр, адрес
и прокрутку. Если после одобрения строка исчезла из списка, `focusFallback`
переведёт фокус на фильтр. Приложение заново проверяет права и команду
пользователя при прямом переходе, скачивании и одобрении. Сам переход
по ссылке не одобряет отзыв.

Импортируйте `HistoryPanel` из корня пакета. Передайте разрешённый сервером
адрес истории строки в `url`. Без `onRefresh` можно читать журнал и сравнивать
версии. Предпросмотр восстановления и запись отключены. Для восстановления
передайте в `onRefresh` функцию повторного чтения записи. Сервер проверяет
права и полноту снимка. Смена `url` очищает историю предыдущей записи
и отменяет ожидание ответов. Сервер мог уже принять отправленное изменение.

В заявках показаны [события внешнего источника](../../examples/starter/web/testdata/consumer/ticket_history.go),
в заказах — встроенный журнал. Для своего интерфейса импортируйте
`createHistory` из `/controllers`, подпишитесь на изменения и вызывайте
`sync({ url, onRefresh })` при открытии, смене записи или прав. При закрытии
отпишитесь. Необязательная функция `load(url, cursor, signal)` заменяет только
чтение журнала. Сохраняйте ссылку на неё между перерисовками.

## Как связать загрузку с черновиком

Передайте `onSession` в `useTusUpload` вместе с собственным `endpoint` или
конфигурацией Flint `client`. Задайте каждому вложению черновика уникальный
стабильный `target`. Приложение само хранит связь и проверяет на сервере,
кому принадлежат черновик и загрузка.

```ts
const upload = useTusUpload({
  endpoint: draft.uploadEndpoint,
  target: draft.attachmentKey,
  onSession: ({ target, uploadUrl, kind }) => saveDraftUpload(target, uploadUrl, kind),
  onComplete: receipt => finishAttachment(receipt),
})
```

После успешного POST (`created`) или HEAD (`resumed`) Flint передаёт
проверенный URL с тем же источником внутри указанного пути загрузки.
Если сессия истекла и создана новая, обработчик получит только новый URL.
Повторные запросы в рамках одного запуска не дублируют событие для того же
URL. Явное возобновление может сообщить его снова и сохраняет исходный
`target`. Сделайте `saveDraftUpload` идемпотентной и обработайте ошибки
сохранения в приложении. Передача файла продолжается, пока работает
обработчик. Итоговый результат приходит в `onComplete`. Храните URL загрузки
в закрытом доступе. Не включайте его в разметку, данные Inertia и логи.
Второй аргумент `onSession` можно передать запросу как сигнал отмены.

Для каждого файла создайте свой контроллер. Во Vue можно передать объект
настроек, `ref` или функцию. Новый запуск берёт текущие настройки.
После паузы загрузка продолжится для исходного черновика.
В [примере учебного расписания](../../examples/starter/web/testdata/consumer/trainingSchedule.ts)
материалы и видеозапись загружаются параллельно. После передачи записи
нужно отдельно проверить её обработку. Если ответ потерян, проверьте
черновик перед повторной отправкой.

В пределах одной панели и сессии можно перезагрузить страницу и продолжить
загрузку неизменённого файла. После нового входа прежняя привязка
недействительна даже для того же пользователя. При входе через приложение
передайте стабильный непрозрачный идентификатор аккаунта в `ownerScope`
и меняйте CSRF-токен при входе. Без подтверждённой привязки или доступа
к хранилищу браузера возобновление работает только в памяти текущего
контроллера. Старые записи без привязки к сессии игнорируются.

Когда форма обнаруживает новый вход в другой вкладке, она очищает выбранные
для возобновляемой загрузки файлы, квитанции и состояние обработки. Галерея
убирает локальные превью и ещё не прикреплённые файлы. Введённый текст
сохраняется в форме. Чтобы снова выбрать файлы, откройте запись заново.
При сохранении квитанции, привязанной к сессии, форма использует JSON.
Это позволяет ещё раз проверить сессию перед обработкой ответа или переходом
на другую страницу. Если во время сохранения сессия сменилась, проверьте
запись перед повторной попыткой.

При проверке сохранённого URL через HEAD Flint считает сессию истёкшей
только при ответе 404 или 410. При временной ошибке, например 429 или 503,
Flint повторяет запрос по тому же URL. При ответе 401 или 403 он останавливает
загрузку. Сохранённый URL можно использовать повторно только в той же
панели и сессии для того же владельца.

Если используете свой сервер загрузок, в ответе на HEAD передайте размер
файла в `Upload-Length` и число уже сохранённых байтов в `Upload-Offset`.
Flint проверяет оба значения до вызова `onSession` при возобновлении.
На каждый успешный PATCH сервер должен вернуть `204 No Content` и увеличить
`Upload-Offset` ровно на размер принятой части файла в байтах. При неверном
подтверждении Flint останавливает загрузку и не вызывает `onComplete`.

## Точки входа пакетов компонентов

Оба пакета `@gratiflow/flint-{react,vue}-components` предоставляют 4 subpath-точки
входа, не зависящие от Inertia и ядра панели:

- `@gratiflow/flint-react-components/ui` (или `vue`): UI-примитивы и
  компоненты раскладки (`Alert`, `Badge`, `Button`, `Card`, `Chart`, `Checkbox`,
  `ChoicePicker`, `Columns`, `DescriptionList`, `Drawer`, `DropdownMenu`,
  `EmptyState`, `FormField`, `Icon`, `IconButton`, `Input`, `MetricCard`,
  `Modal`, `Panel`, `Popover`, `Rating`, `RowActions`, `Select`, `Skeleton`,
  `Stack`, `Tabs`, `Tooltip`, `TreePicker`), тип `RowActionsProps`, открытые
  SVG-иконки (`registerIcons`) и автономные хелперы `notify` / `confirmAction`.
- В основных SDK `@gratiflow/flint-{react,vue}` дополнительно доступны
  `FieldRenderer`, богатые редакторы (`MarkdownEditor`, `CodeEditor`,
  `ColorField`, `TagsField`, `KeyValueField`, `JSONRepeaterField`),
  Top-Layer меню `Popover`/`DropdownMenu`/`RowActions` без обрезки внутри
  таблиц и регистрация команд палитры `Cmd/Ctrl+K` через `registerSearchCommands`.
- `@gratiflow/flint-react-components/datagrid` (или `vue`): презентационный рендерер
  `DataGrid` со стилями и элементами управления; сортировку, фильтрацию,
  пагинацию и авторизацию обеспечивает хост-приложение.
- `@gratiflow/flint-react-components/form` (или `vue`): контролируемая `Form`,
  `FormField`, `SelectionForm`.
- Корневой экспорт `.` — все компоненты и типы вместе.

```tsx
import { Button, Badge, Panel } from '@gratiflow/flint-react-components/ui'
import { DataGrid } from '@gratiflow/flint-react-components/datagrid'
import { Form } from '@gratiflow/flint-react-components/form'
```

```vue
<script setup lang="ts">
import { Button, Badge, Panel } from '@gratiflow/flint-vue-components/ui'
import { DataGrid } from '@gratiflow/flint-vue-components/datagrid'
import { Form } from '@gratiflow/flint-vue-components/form'
</script>
```

## Совместимость с Tailwind CSS v4

Стили Flint используют явный порядок CSS Cascade Layers:

```css
@layer theme, base, datagrid, flint.tokens, flint.base, flint.layout, flint.components, flint.utilities, components, utilities;
```

Благодаря этому Tailwind Preflight (`@layer base`) не ломает отступы и границы
компонентов Flint, а ваши утилитарные классы Tailwind (`@layer utilities`)
переопределяют стили Flint без `!important`. Достаточно импортировать
`@import "tailwindcss";` вместе со стилями Flint.

## panelFetch

Импортируйте `panelFetch` из `@gratiflow/flint-react` или
`@gratiflow/flint-vue`. Используйте URL от сервера вместе с префиксом
панели и параметрами запроса. Для адресов приложения [подключите маршруты
в Laravel Go](routing.md). Вызов доступен на странице панели.

```ts
async function download(url: string, signal: AbortSignal) {
  const response = await panelFetch(url, { signal, cache: 'no-store' })
  if (!response.ok) throw new Error(await response.text())
  if (response.status === 204) return
  const name = response.headers.get('Content-Disposition')
  return { name, file: await response.blob() }
}
```

В `PanelFetchOptions` доступны `method`, `headers`, `body`, `cache`, `signal`
и `retryOnCsrf`. Передавайте Blob, FormData, URLSearchParams, массив байтов
или поддерживаемый браузером поток. Для FormData браузер сам задаст границу
частей. Для JSON сериализуйте данные и задайте тип содержимого. SDK управляет
сессией и заголовками CSRF, переход по перенаправлению запрещён.

При HTTP-ошибке доступен исходный `Response`. Проверьте статус и прочитайте
тело один раз. Для потока используйте `response.body?.getReader()` и отмените
чтение, когда результат больше не нужен. Недопустимый адрес, отмена и сбой
сети приводят к исключению. При потере ответа результат записи неизвестен.

`panelFetch` возвращает `Promise<Response>`. Импортируйте `isPanelFetchError`,
`PanelFetchError` и тип `PanelFetchErrorCode` из корня того же пакета.
Только `PanelFetchError` (`extends TypeError`, `dispatched: false`)
указывает, что SDK отклонил запрос до вызова `fetch`. При сбое сети
`TypeError` возможен и после того, как сервер сохранил изменения.

```ts
async function archive(url: string) {
  try {
    return await panelFetch(url, { method: 'POST' })
  } catch (error) {
    if (!isPanelFetchError(error)) throw error
    const code: PanelFetchErrorCode = error.code
    return { dispatched: error.dispatched, code }
  }
}
```

Определяйте причину по полю `code`. Возможные значения — `missing_document`,
`invalid_policy`, `invalid_target`, `route_not_enabled`, `conflicting_scope`,
`invalid_method`, `method_override_forbidden` и `invalid_headers`.
При проверке полей по мере ввода `panelRequest` возвращает ошибку с кодом
`invalid_precognition_method`, если метод отличается от POST, PUT и PATCH.

По умолчанию запрос отправляется один раз. Если Flint подтвердил отказ
419 до запуска обработчика в той же сессии, SDK обновит токен для следующего
вызова. С `retryOnCsrf: true` возможен один повтор с воспроизводимым телом.
Одноразовый поток, отмена, смена страницы или сессии, обычный 419 и ответ
приложения исключают повтор. При подтверждённой смене независимой сессии
Flint может открыть страницу входа.

`panelRequest` и `usePanelRequest` сохраняют разбор JSON и прежний
однократный повтор при подтверждённом отказе CSRF. Для совместимости эти
функции по-прежнему получают HTTP-ответ и для адресов внутри панели,
отсутствующих в списке маршрутов. При независимом входе к таким запросам
не добавляются cookie и токены панели. Противоречащие друг другу правила
блокируют запрос. Новые маршруты приложения
[подключайте явно](routing.md#как-подключить-маршруты-приложения-к-panelfetch)
и вызывайте через `panelFetch`. Для команд коллекции
действуют [правила явного повтора](actions-and-data.md). При обновлении с
RC.4 для новых возможностей соберите согласованные версии сервера и клиента.

## Как определить исход запроса

Импортируйте `classifyRequestOutcome` и тип `RequestOutcomeKind` из
`@gratiflow/flint-react/controllers` или `@gratiflow/flint-vue/controllers`.
Передайте ответ в `classifyRequestOutcome({ response, signal })` или вызовите
`classifyRequestOutcome({ error, signal })` в блоке `catch`. Функция оставит
тело ответа непрочитанным. Можно также передать `{ status, headers, data }`.

| `kind` | Значение |
| --- | --- |
| `ok` | HTTP 2xx. Если нужно подтверждение в теле ответа, проверьте его отдельно. |
| `local_refusal` | SDK отклонил эту попытку до отправки запроса. |
| `aborted` | Сработал сигнал отмены или возникла ошибка `AbortError`. Отмена имеет приоритет. |
| `validation` | HTTP 422 |
| `conflict` | HTTP 409 |
| `session_changed` | 401, 419, ответ 403 с `X-CSRF-Error: token-mismatch` или отказ с `X-Flint-CSRF-Recovery: session-changed` |
| `denied` | Обычный ответ 403 или 404 |
| `error` | Остальные ответы 4xx |
| `unknown` | Сбой сети, непрозрачное перенаправление, отсутствие статуса, ответ 5xx или другой неподтверждённый результат |

При исходе `unknown` проверьте запись перед повтором. Если SDK отклонит
повтор идемпотентной операции до отправки, исходная операция останется
в фазе `unknown` и сохранит блокировку `PendingWrite`, если она была.
Поле `outcome` контроллера записи покажет `local_refusal` для новой попытки.
Редактор команд повторно использует исходное тело запроса и `requestId`.
Команды коллекции после 419 не повторяют Apply автоматически.

## Как обновлять данные панели

Для каждого независимого запроса на чтение вызовите `usePanelRequest<T>()`
один раз. В Vue поля состояния доступны через ref. После `execute(url)`
проверьте `outcome` и `lastSuccessAt` (время последнего успешного запроса,
по умолчанию в миллисекундах с начала эпохи Unix).

- При сбое сети или ответе 5xx флаг `unavailable` равен `true`. Если
  предыдущая загрузка прошла успешно, `data` сохраняет её результат,
  а `stale` тоже равен `true`. При ответе 422 ошибки валидации доступны
  в `data` результата вызова. Они не заменяют ранее загруженные данные.
- При ответе 401, 403, 404 или 419 данные и время последнего успеха
  сразу сбрасываются. При смене записи вызовите `setScope(recordKey)`
  или передайте `{ scope: recordKey }` в хук. Смена `scope` отменяет
  прежние запросы и очищает состояние. Одной смены URL для этого недостаточно.
- По умолчанию `empty` отмечает успешный ответ с `null`, `undefined`,
  пустой строкой или пустым массивом. Значения `0` и `false` считаются
  данными. Для своего формата задайте проверку `isEmpty`.

Для фонового обновления вызывайте `execute(url, { background: true })`.
Одновременные фоновые GET с одинаковыми URL и сигналом отмены объединяются,
если нет тела и проверки Precognition. Пока вкладка скрыта или действует
`setEditing(true)`, сохраняется только последний отложенный запрос. Он
выполнится, когда вкладка будет видна и правка завершится (`setEditing(false)`).
Запросы на запись не объединяются. Вызов `abort()` отменяет запросы
и сохраняет последний результат, а `reset()` также очищает его.

## Как защитить черновик

Импортируйте [`useDraftGuard(active, options)`](custom-pages.md#защита-редактора-через-usedraftguard)
из корня пакета. В React передайте логическое значение и `DraftGuardOptions`.
В Vue доступны `MaybeRefOrGetter<boolean>` и `MaybeRefOrGetter<DraftGuardOptions>`,
поэтому параметры можно менять, пока защита активна. Задайте `revision`,
чтобы новая правка отменяла прежнее согласие на переход. Сохраните результат
вызова в `guard` и перед закрытием боковой панели проверьте
`await guard.requestLeave()`.

Если пользователь отклонит переход назад или вперёд, Flint сохранит черновик
и восстановит URL редактора. Без Navigation API после перезагрузки Flint
использует сохранённую позицию в истории Inertia. Если позиция неизвестна
или не изменилась, при общем входе переходом управляет приложение.
При независимом входе Flint заново проверяет доступ на сервере, в том числе
при восстановлении страницы из кеша переходов назад и вперёд.

## Обновление SDK

Для Flint `v1.0.0-rc.6` зафиксируйте версию npm-пакета `1.0.0-rc.6`.
Если npm возвращает `ETARGET` из-за устаревших данных в кеше, выполните
`npm install --prefer-online` в каталоге клиента.
Предрелизные версии выходят в канале `next`.

```sh
go run . flint:upgrade --apply --client=react
cd flint-ui/react
npm install --save-exact @gratiflow/flint-react@1.0.0-rc.6
npm run typecheck:extensions
npm run build
```

Для Vue укажите `--client=vue`, `flint-ui/vue` и `@gratiflow/flint-vue@1.0.0-rc.6`.

Полный перечень экспортов доступен в справочниках
[React SDK](../../reference/sdk/react.md) и [Vue SDK](../../reference/sdk/vue.md),
подробный гид по примитивам и кастомным ячейкам — в
[UI-компонентах и ячейках](ui-components.md), а интерактивные примеры — в
[галерее компонентов](../ui-components.md).
