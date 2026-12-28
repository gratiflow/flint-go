# Обновление Flint

Инструкция описывает обновление приложения до предрелизного кандидата Flint
`v1.0.0-rc.1` и Laravel Go `v0.5.0`. Перед обновлением сделайте резервную копию
базы данных и зафиксируйте текущие версии зависимостей.

> **Согласованность версий (`v1.0.0-rc.1` и `v1.0.0-rc.2`):**
> Обновляйте `go.laravel.com`, `flint-go`, `flint-go-assets`, опциональные
> адаптеры `integrations/*` и собственный npm SDK синхронно на одном канале.
> Новые API из `main` (`BaseModules`/`FullModules`, `PasswordHasher`,
> `WithEmbeddedBackground`, `monitor.Health`, `TypedSettingsPage`, `MoneyMinor`,
> `ScaledInt`, `useTusUpload`, `MediaPreview`) требуют `v1.0.0-rc.2+`.
> Сделайте резервную копию БД и выполните `go run . flint:doctor --strict --json`
> до открытия трафика.

## Матрица соответствия версий

| Канал | `flint-go` | `flint-go-assets` | `@gratiflow/flint-*` | `integrations/*` | `go.laravel.com` |
| --- | --- | --- | --- | --- | --- |
| Опубликованный RC.1 | `v1.0.0-rc.1` | `v1.0.0-rc.1` | `1.0.0-rc.1` | `v0.1.0-rc.1` | `v0.5.0` |
| Готовящийся RC.2 (`main`) | `v1.0.0-rc.2` | `v1.0.0-rc.2` | `1.0.0-rc.2` | `v0.1.0-rc.2` | `v0.7.0` |

## Подключаемые модули API после проверки кандидата RC.2

[REST API ресурсов](resource-api.md) подключается явно в ветке разработки.
Само обновление хоста не публикует ресурсы и маршруты OAuth. Сохраните
модель сессии Laravel Go, обработчик и таблицу персональных токенов.
Выполните миграции только подключённых модулей. До включения делегирования
согласуйте идентификаторы издателя и клиентов во всех процессах.
Для отката сохраните предыдущий код и резервную копию базы.
При откате сначала уберите маршруты и сохраните журнал отзывов.

Для записи через REST проверьте право `List` на целевую строку и передавайте
её канонический ID. Маршрут списка можно оставить выключенным. API повторяет
проверку видимости под блокировкой, в том числе после обработчиков предыдущих
строк пакета. Объявите дополнительные маршруты в `Publication.Endpoints`.
В управляемой публикации выберите нужные разрешения. Для расширения прав
выдайте и зарегистрируйте новый ключ. Прежний ключ сохранит свои ограничения.
Внешние источники истории должны соблюдать `Query.Limit` и возвращать
запрошенный ID версии при вызове `Find`.

Для загрузки и скачивания файлов настройте приватное хранилище. Для загрузки
и отвязки файлов потребуется колонка ревизии. До включения
записи через импорт выполните миграции журнала и подтверждений на подключении
записи модели. Проверьте права на поиск связанных записей. В панели и API
`Import.Unique` теперь использует пакетный поиск через `WHERE IN`.
Декларации совместимы. Посторонние скрытые записи больше не блокируют
предпросмотр, применение и повторное получение результата. Если наличие
значения конфиденциально, запретите сравнение до поиска через
`AuthorizeFields` или `Import.Authorize`. Проверьте [условия поиска и
индексы](actions-and-data.md#производительность-импорта).

Для гостевого импорта и задач нужна доверенная функция `Publication.GuestID`. Только
фоновым операциям нужен воркер. Если используете `api/jobstore`, подключите
его миграцию, общий ключ приложения и одну надёжную очередь для обоих
процессов. Если `api.RequiresFreshDecision(ctx)` возвращает true, проверяйте
права в первоисточнике, минуя кэш. См. [фоновые операции](resource-api.md#фоновые-операции).

## 1. Зафиксируйте текущее состояние

```sh
go list -m github.com/gratiflow/flint-go go.laravel.com
go run . flint:doctor --json
go run . flint:upgrade --json
```

## 2. Обновите Go-модули

Обновляйте Laravel Go (`v0.5.0`), ядро `flint` и модуль предсобранных ассетов
`flint-go-assets` синхронно на канале `v1.0.0-rc.1`:

```sh
go get go.laravel.com@v0.5.0
go get github.com/gratiflow/flint-go@v1.0.0-rc.1
go get github.com/gratiflow/flint-go-assets@v1.0.0-rc.1
```

Для перехода на `v1.0.0-rc.2+` используйте `@v0.7.0` и `@v1.0.0-rc.2` (команды
`@v1.0.0` предназначены только для стабильного релиза). Если вы используете опциональные адаптеры (`gouploads`,
`mediaresizer`, `mcp`, `analytics`, `authhub`, `notifyhub`, `oidc`, `locks`),
обновите их до соответствующего тега `v0.1.0-rc.1`:

```sh
go mod tidy
go mod verify
```

### Обновление Laravel Go до `v0.7.0` (`v1.0.0-rc.2+`)

В `v1.0.0-rc.2` базовая зависимость `go.laravel.com` обновлена с `v0.5.0` до
`v0.7.0`. При переходе на `v1.0.0-rc.2+`:

- Обновите `go.laravel.com` до `v0.7.0` (`go get go.laravel.com@v0.7.0`).
- Замените прямую запись в `options.Middleware.Proxies` на
  `options.Middleware.TrustedProxies` (или используйте
  `flint.ConfigureTrustedProxies`, который заполняет `TrustedProxies` и
  опциональный `TrustedHeaders`).
- Сравнивайте значения `numeric.Decimal` через `.Equal(...)` или `.Cmp(...)`, а
  не через `==` (в `v0.7.0` тип `numeric.Decimal` стал несравнимым).
- Колонки модели типа `crypt.Encrypted[T]` отклоняются по принципу fail-closed
  при объявлении обычных полей CRUD в `flint.Resource[T]`.

### Основные изменения Go API в v1.0.0-rc.1

- **Laravel Go v0.5.0:** поддержка `go.laravel.com/lang` (`lang/*.json`) и
  адаптеров AI SDK (`ai.LaravelAgent`, `ai.LaravelPrompt`).
- **Модульная декомпозиция корневого пакета (`v1.0.0-rc.1+`):** доменные модули вынесены
  в отдельные подпакеты без циклов импортов: `access` (`Module`, `Config`,
  `Preview`, `Policies`, `ScopeRef`), `adminauth` (`Module`, `Config`,
  `SecurityConfig`, `SSOProvider`), `profile` (`Module`, `StaffModule`,
  `FieldsFromForm`), `operations` (`Module`, `Config`, `Export`, `Import`,
  `ExportFile`), `history` (`AuditModule`, `For`, `AuditSource`), `inbox`
  (`Module`, `Preferences`, `Message`, `Kind`), `monitor` (`Queues`,
  `QueueTarget`, `Workflows`, `ModelFields`), `dashboard` (`Widget`,
  `CountModel`, `SumModel`, `AvgModel`, `TrendCount`, `TrendSum`), `authmail`.
- **Единый `flint.Resource[T]` и разделение MCP:** опции модели
  задаются прямо в `flint.Resource[T]` (без `ModelOptions`). Пакет `github.com/gratiflow/flint-go/mcp`
  содержит публичные проекции, контракты и типы `mcp.Developer*`, а
  `github.com/gratiflow/flint-go/integrations/mcp` (`v0.1.0-rc.1`) — опциональный
  stdio/Remote OAuth 2.1 сервер.
- **Семь подфасадов `*flint.Panel`:** используйте `panel.Records()`,
  `panel.Access()`, `panel.Auth()`, `panel.Operations()`, `panel.Appearance()`,
  `panel.History()` и `panel.Inbox()`.
- **Вынесенные ассеты:** внешние потребители встроенного UI передают
  `ClientFS: flintreact.FS()` или `flintvue.FS()` из
  `github.com/gratiflow/flint-go-assets/{react,vue}` (либо `os.DirFS(...)` для
  собственной сборки).
- **Вынесенные интеграции:** `authhub`, `notifyhub`, `oidc` и `locks`
  импортируются из `github.com/gratiflow/flint-go/integrations/<name>`.
- **Именованные поля структур:** используйте литералы с именованными полями для `flint.Config`,
  `flint.Resource[T]`, `flint.Grid`, `flint.GridAction`,
  `adminauth.Config`, `resource.Mutation`, `resource.GridPresentation`
  и `resource.GridFilterLinks`.

### Вызовы монитора процессов

В `v1.0.0-rc.1` у `monitor.WorkflowConfig` удалены методы `List`, `Detail` и
`Summary`. Обновите и вызовы с выводом типа результата через `:=`.
Внутренние функции Flint недоступны внешнему Go-приложению.

Для интерфейса оператора зарегистрируйте [`monitor.Workflows(cfg)`](monitoring-and-observability.md)
вместе с Access. Включайте `DefaultJournalSummary` только для встроенного
SQL-журнала без префикса таблиц и без `AllowRun`.

Если данные нужны в Go, используйте методы `List`, `Find` и `Entries`
нативного хранилища Laravel. Сохраните ограничения по сценариям и отдельным
запускам. Не выводите содержимое задач и исходные ошибки.
Прямой замены `Summary` нет. Для кода, который читал `rows[i].Total`,
[пример для приложения](../../testdata/docs/guides/workflow.go) считает
запуски одного сценария за указанный интервал, включая обе границы.
Сначала проверьте право оператора на общую статистику приложения,
затем передайте подключение журнала. Если нужен `AllowRun`, сохраните
это ограничение и отключите сводку.

<!-- source: testdata/docs/guides/workflow.go | func WorkflowTotal -->
```go
func WorkflowTotal(ctx context.Context, cfg monitor.WorkflowConfig, journal *db.DB, name string, from, through time.Time) (int, error) {
    if _, ok := cfg.Scenarios[name]; !ok || !cfg.DefaultJournalSummary || cfg.AllowRun != nil {
        return 0, access.ErrDenied
    }
    q := db.Table("workflow_runs").On(journal.Writer()).
        WhereEq("workflow", name).WhereGe("created_at", from).WhereLe("created_at", through)
    if journal.Dialect() == db.MySQL || journal.Dialect() == db.MariaDB {
        q = q.WhereRaw("cast(workflow as binary) = cast(? as binary)", name)
    }
    return q.Count(ctx)
}
```

## 3. Обновите кастомный React или Vue клиент

Если вы используете только `flint-go-assets`, этот шаг можно пропустить.

Для собственного клиентского каталога примените автоматическую миграцию с
устаревшего `file:flint-sdk.tgz` на npm-пакеты канала `next` (`1.0.0-rc.1`;
тег `latest` зарезервирован для стабильного `v1.0.0`), перенесите импорты
контроллеров и примитивов записи в subpath `/controllers` и пересоберите бандл:

```tsx
// Перенесено из корня '@gratiflow/flint-react' в '/controllers'
import { createWriteState, type WriteEngine } from '@gratiflow/flint-react/controllers'
```

Если код напрямую импортировал `computeChartGeometry`, `defaultChartValueFormat`
или `ChartGeometry` из корня `@gratiflow/flint-{react,vue}`, перенесите их
импорт в `@gratiflow/flint-react-components/ui` (или `vue-components/ui`).

```sh
go run . flint:upgrade --apply
cd flint-ui/react
npm install @gratiflow/flint-react@1.0.0-rc.1
npm run typecheck:extensions
npm run build
```

Для Vue укажите `flint-ui/vue` и `@gratiflow/flint-vue@1.0.0-rc.1`. Новые
клиентские каталоги поддерживают `npm run dev` (Vite HMR в `APP_ENV=local`) и
автообнаружение директорий `pagesDir`, `fieldsDir`, `cellsDir` и `widgetsDir`.

## 4. Политика матрицы обновлений (`upgradeFrom`)

Список `upgradeFrom` в `testdata/release/versions.json` принимает только
стабильные теги той же основной версии. До первого стабильного выпуска он
остаётся пустым. Локальная матрица по умолчанию начинает с коммита `129df100`.

После публикации тега кандидата загрузите его и выполните команду из более
поздней ревизии той же серии. Этот отдельный сценарий использует локальный тег
Git и собирает SDK исходной и целевой версий независимо.

```sh
make test-upgrade-matrix FLINT_TEST_UPGRADE_FROM=v1.0.0-rc.1
```

Исходный кандидат (`v1.0.0-rc.1` или более поздний) должен быть предком целевой
ревизии. Целью может быть следующий кандидат той же серии или стабильный
`v1.0.0`. Для цели с тегом версия SDK определяется по тегу. Без тега по
умолчанию используется стабильная версия SDK. Для локального кандидата задайте
`FLINT_CANDIDATE_RC` и `FLINT_SDK_VERSION` **целевой** версии. Перед проверкой
стабильной версии снимите оба переопределения. Этот сценарий не расширяет
гарантии `upgradeFrom` и не проверяет доступность пакетов в реестрах.

## 5. Примените миграции и проверьте деплой

```sh
go run . migrate
go run . flint:doctor --strict --json
```

Перед переключением трафика проверьте:

1. Совпадение `sdkVersion`, `sdkFingerprint`, `contract` и `capabilities` в
   выводе `flint:doctor --json`.
2. Редирект гостя, вход сотрудника, отказ 403 для обычного пользователя,
   разрешённую запись, запрещённую запись и конфликт устаревшей ревизии.
3. Откат: в случае несовместимости откатывайте Go-бинарник, воркер очередей и
   каталог `dist/` целиком вместе. Откат бинарника не отменяет миграции БД —
   при необходимости восстанавливайте БД из резервной копии.
