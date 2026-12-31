# Обновление Flint

Инструкция описывает обновление приложения до предрелизного кандидата Flint
`v1.0.0-rc.5` и Laravel Go `v0.7.0`. Перед обновлением сделайте резервную копию
базы данных и зафиксируйте текущие версии зависимостей.

> **Согласованность версий**
> Обновляйте `go.laravel.com`, `flint-go`, `flint-go-assets`, опциональные
> адаптеры `integrations/*` и собственный npm SDK синхронно на одном канале.
> API из RC.2 (`BaseModules`/`FullModules`, `PasswordHasher`,
> `WithEmbeddedBackground`, `monitor.Health`, `TypedSettingsPage`, `MoneyMinor`,
> `ScaledInt`, `useTusUpload`, `MediaPreview`) требуют `v1.0.0-rc.2+`.
> Сделайте резервную копию БД и выполните `go run . flint:doctor --strict --json`
> до открытия трафика.

## Матрица соответствия версий

| Канал | `flint-go` | `flint-go-assets` | SDK и компоненты React/Vue | `integrations/*` | `go.laravel.com` |
| --- | --- | --- | --- | --- | --- |
| RC.1 | `v1.0.0-rc.1` | `v1.0.0-rc.1` | `1.0.0-rc.1` | `v0.1.0-rc.1` | `v0.5.0` |
| RC.2 | `v1.0.0-rc.2` | `v1.0.0-rc.2` | `1.0.0-rc.2` | `v0.1.0-rc.2` | `v0.7.0` |
| RC.3 | `v1.0.0-rc.3` | `v1.0.0-rc.3` | `1.0.0-rc.3` | `v0.1.0-rc.3` | `v0.7.0` |
| Предыдущий RC.4 | `v1.0.0-rc.4` | `v1.0.0-rc.4` | `1.0.0-rc.4` | `v0.1.0-rc.4` | `v0.7.0` |
| Текущий RC.5 | `v1.0.0-rc.5` | `v1.0.0-rc.5` | `1.0.0-rc.5` | `v0.1.0-rc.5` | `v0.7.0` |

## Переход с RC.4

Версии Go 1.27.5, Laravel Go `v0.7.0` и клиентского контракта `9` остались
прежними. Новых миграций базы данных нет. Установите готовые клиенты RC.5
или пересоберите свой клиент с SDK `1.0.0-rc.5`. Разверните всю сборку
клиента вместе с обновлённым сервером. При обновлении списка операций
клиент передаёт заголовок `X-Flint-Operation-Scope`. По нему сервер
проверяет, не изменился ли владелец или раздел данных.

- В структурах Go, которые получили новые поля, например `flint.ActionEffect`,
  замените позиционную инициализацию на именованную.
- Перед включением новых возможностей проверьте `flint-manifest.json`.
  Для [действий над одной записью](actions-and-data.md#предзаполнение-формы-действия-и-зависимый-выбор)
  с `ResolveForm` нужна поддержка `actionFormState`. Зарегистрируйте
  собственные редакторы полей, которые используете в формах действий.
  Для [страниц с виджетами](custom-pages.md#страница-заказов-на-go)
  требуется `Flint/Widgets`.
- Проверьте совпадающие ключи переводов. Подпись поля или компонента
  имеет приоритет перед `LocaleOptions.Messages`, даже если подпись задана
  для языка, а сообщение панели — для его регионального варианта.
  Сообщения панели имеют приоритет перед переводами Laravel.
- При независимом входе `panelRequest` и `usePanelRequest` не отправляют
  cookie и токены панели на незарегистрированные адреса внутри панели.
  Подключайте [маршруты приложения](routing.md#как-подключить-маршруты-приложения-к-panelfetch)
  через `panel.FetchRoutes()`. Добавляйте `flint.WithSiteSession()` только
  там, где обработчику нужна сессия сайта.
- Если вы используете [собственный сервер TUS](sdk.md#как-связать-загрузку-с-черновиком),
  проверьте ответы на HEAD и PATCH. Для HEAD нужны `Upload-Length` и
  `Upload-Offset`. Успешный PATCH должен вернуть HTTP 204 и точное новое
  значение `Upload-Offset`. Если не задать `chunkSize`, `useTusUpload`
  использует размер блока, заданный транспортом по умолчанию.

## Переход с RC.3

Действия с `Run` продолжают работать без изменений. Новых миграций базы
данных нет. Для [выбора записей и расчёта последствий](actions-and-data.md#выбор-записей-и-расчёт-последствий)
установите готовые клиенты RC.5 или пересоберите свой клиент с SDK
`1.0.0-rc.5` и поддержкой `collectionActionPlans`.

Для `Selection` укажите `SelectionSource`, если вы заменили обработчик списка
или используете `ListScope` вместе с `AllAccessibleRows`. Выбирайте
`flint.ResourceSelection()`, только если подходят стандартные правила ресурса.
В режиме `AllAccessibleRows` стандартная выборка игнорирует `DefaultFilters`
и `ListScope`. Обязательные ограничения задавайте через `Scope` и политики
доступа.

Если используете `Plan`, проверяйте `PlanVersion` в `Apply` в той же транзакции,
в которой записываете изменения. Включайте `Idempotent`, только если приложение
предотвращает повторное выполнение по идентификатору запроса.

## Переход с RC.2

Версия Laravel Go остаётся `v0.7.0`. Прежде чем [менять маршруты CRUD](routing.md),
обновите готовые клиенты или пересоберите свой клиент с SDK `1.0.0-rc.5`.
Если вы не переопределяете маршруты и права на действия, они останутся прежними.

[Встроенные воркеры](background-operations.md) теперь запускают восстановление
сразу при старте. Если сначала нужно получить блокировку базы данных или
запустить сервис, укажите зависимость через `Module.Requires` и подготовьте
сервис или блокировку в `ServerRuntime`.

## Подключаемые модули API

Начиная с RC.2, [REST API ресурсов](resource-api.md) подключается явно.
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

Если вы использовали сборку из ветки разработки, уберите `revision` из
запросов создания. При обновлении передавайте ревизию, например
`{"values":{"stock":3},"revision":"7"}`. Для удаления указывайте
`If-Match: "7"`. Передавайте один заголовок типа содержимого JSON, соблюдайте
регистр имён полей и исключите повторяющиеся ключи.

Если вы требуете MFA, проверьте ранее выданные токены администраторов и
ключи MCP. Если способ подтверждения неизвестен, отзовите и перевыпустите
их. С модулем Access для отзыва токенов администратора требуется право
`apitokens.AdminRevoke`. Без Access разрешите `apitokens.ActionRevoke` в
`ManagementConfig.Authorize`. Для отзыва токенов владельца дополнительно
нужен статус владельца или разрешение через `AuthorizeOwnerRevoke`.
При повторе [ротации сервисного ключа](resource-api.md#ротация-сервисных-ключей-и-восстановление-после-сбоев)
сохраняйте исходную политику.

Для передачи файлов настройте приватное хранилище. Для загрузки и отвязки
файлов нужна колонка ревизии. Выполните миграции журнала и подтверждений
импорта на подключении записи модели. Если одним API пользуются гости и
клиенты с `BindAccess`, а у панели свой префикс, выполните
`operations.ImportMigrations` дважды. Передайте стандартный префикс (`""`)
и префикс панели. Проверьте права на поиск связанных записей.

`Import.Unique` использует пакетный поиск через `WHERE IN`. При использовании
`UniqueScope` или `UniqueResolver` объявите поля `Unique`. Удалите
неиспользуемые обработчики. Проверьте права чтения всех сравниваемых полей,
включая неизменённые значения. Посторонние скрытые записи больше не блокируют
импорт. Если наличие значения конфиденциально, запретите сравнение до
поиска через `AuthorizeFields` или `Import.Authorize`.
Проверьте [условия поиска и индексы](actions-and-data.md#производительность-импорта).

Для гостевого импорта и задач нужна доверенная функция `Publication.GuestID`.
Если `api.RequiresFreshDecision(ctx)` возвращает true, проверяйте права
в первоисточнике, минуя кэш. При штатной доставке
[фоновых задач](resource-api.md#фоновые-операции) настройте одинаковые
устойчивые очереди в обоих процессах и запустите воркер для каждой очереди.
Для `api/jobstore` подключите миграцию и общий ключ приложения. До отправки
заданий с опциями очереди одновременно обновите воркеры и планировщики.
Воркеры по-прежнему читают старые сообщения с одним ID.

Запланируйте `RedispatchJobs` для восстановления задач. По умолчанию
встроенное хранилище допускает один повтор через 30 секунд при временном
сбое до запуска обработчика. Укажите `Jobs.Retry.Tries = 1`, чтобы отключить
этот повтор. Для хранилищ без `JobDeferrer` повтор возможен при очередном
проходе планировщика после истечения шестиминутной аренды.

## 1. Зафиксируйте текущее состояние

```sh
go list -m github.com/gratiflow/flint-go go.laravel.com
go run . flint:doctor --json
go run . flint:upgrade --json
```

## 2. Обновите Go-модули

Обновите Laravel Go и оба модуля Flint.

```sh
go get go.laravel.com@v0.7.0
go get github.com/gratiflow/flint-go@v1.0.0-rc.5
go get github.com/gratiflow/flint-go-assets@v1.0.0-rc.5
```

Обновите [подключённые адаптеры](integrations.md#установка-согласованных-версий)
до `v0.1.0-rc.5`.
Затем проверьте зависимости и убедитесь, что в `go.mod` нет локальных замен
`replace` для Flint.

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
  `github.com/gratiflow/flint-go/integrations/mcp` — опциональный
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

Команда `flint:upgrade --apply` заменяет устаревшую зависимость
`file:flint-sdk.tgz` на пакет из npm. Зафиксируйте версию SDK, соответствующую
ядру Flint. Тег `next` может указывать на более новый кандидат. Перенесите
импорты контроллеров и примитивов записи в `/controllers`.

```tsx
// Перенесено из корня '@gratiflow/flint-react' в '/controllers'
import { createWriteState, type WriteEngine } from '@gratiflow/flint-react/controllers'
```

Если код напрямую импортировал `computeChartGeometry`, `defaultChartValueFormat`
или `ChartGeometry` из корня `@gratiflow/flint-{react,vue}`, перенесите их
импорт в `@gratiflow/flint-react-components/ui` (или `@gratiflow/flint-vue-components/ui`).

```sh
go run . flint:upgrade --apply --client=react
cd flint-ui/react
npm install --save-exact @gratiflow/flint-react@1.0.0-rc.5
npm run typecheck:extensions
npm run build
```

Для Vue укажите `--client=vue`, `flint-ui/vue` и `@gratiflow/flint-vue@1.0.0-rc.5`.
Если вы напрямую используете пакет
компонентов, зафиксируйте ту же версию для него.

Новые клиентские каталоги поддерживают `npm run dev` (Vite HMR в `APP_ENV=local`) и
автообнаружение директорий `pagesDir`, `fieldsDir`, `cellsDir` и `widgetsDir`.

## 4. Политика матрицы обновлений (`upgradeFrom`)

В `upgradeFrom` файла `testdata/release/versions.json` можно указать только
более ранние стабильные теги той же основной версии. Пока список пуст,
следующая команда проверяет переход с коммита `129df100` на `HEAD` в SQLite,
PostgreSQL и MySQL.

```sh
make test-upgrade-matrix
```

Не указывайте теги RC.1 или RC.2 в `FLINT_TEST_UPGRADE_FROM`. Отдельная
проверка перехода с тега кандидата допускает исходные версии только начиная
с `v1.0.0-rc.3`. Исходный коммит должен быть предком следующего кандидата той
же серии или стабильного `v1.0.0`. Эта проверка не расширяет гарантии
`upgradeFrom` и не проверяет публикацию пакетов.

Чтобы проверить переход с RC.4 на RC.5, получите оба тега в репозитории Flint и выполните команду из его корня.

```sh
FLINT_TEST_UPGRADE_FROM=v1.0.0-rc.4 FLINT_TEST_UPGRADE_TO=v1.0.0-rc.5 \
  FLINT_CANDIDATE_RC=5 FLINT_SDK_VERSION=1.0.0-rc.5 make test-upgrade-matrix
```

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
