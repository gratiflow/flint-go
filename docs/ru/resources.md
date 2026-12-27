# CRUD-ресурсы на моделях Laravel Go

Когда вам нужен стандартный список, карточка просмотра, создание, редактирование,
корзина, восстановление, история изменений и экспорт поверх модели Laravel Go,
достаточно объявить типизированный ресурс через `flint.Model` и передать его в
`flint.CRUD(...)`.

## Минимальная декларация ресурса

Модель и миграции остаются в коде приложения Laravel Go без каких-либо UI-методов
на структуре модели:

<!-- source: testdata/docs/guides/guides.go | func ProductResource -->
```go
func ProductResource() flint.Registration {
    return flint.Model(flint.Resource[Product]{
        Key:   "products",
        Title: "Товары",
        Fields: []flint.Field{
            fields.Text("sku", "Артикул", fields.Sortable(), fields.Searchable(), fields.Editable(), fields.Required()),
            fields.Text("name", "Название", fields.Sortable(), fields.Searchable(), fields.Editable(), fields.Required()),
            fields.Text("seller.name", "Продавец"),
            fields.Select("status", "Статус", []resource.Choice{
                {Value: "draft", Label: "Черновик"},
                {Value: "active", Label: "Активен"},
            }, fields.Editable()),
        },
        Concurrency: flint.Concurrency{RevisionColumn: "revision"},
        Scope: func(ctx context.Context, q *model.Builder[Product]) *model.Builder[Product] {
            return q.WhereEq("tenant_id", currentTenantID(ctx))
        },
        Authorize: func(ctx context.Context, op resource.Operation, row *Product) error {
            if !canManageProducts(ctx, op, row) {
                return resource.ErrForbidden
            }
            return nil
        },
    })
}
```

Зарегистрируйте ресурс в `flint.New`:

```go
panel := flint.New(cfg, flint.Shell(
    flint.CRUD(ProductResource()),
)...)
```

## Что работает из коробки

- **Минимум импортов и бойлерплейта:** большинство ресурсов обходятся двумя
  импортами (`flint` и `flint/resource/fields`). Групповые хелперы
  `fields.EditableFields(...)` и `fields.Merge(...)` помечают редактируемые поля
  пакетом, `fields.ColSpan(2)` / `fields.ColSpanFull()` задают ширину колонки в
  форме, а `fields.Summarize(resource.SummarySum)` выводит серверную строку итогов.
- **Корзина и окончательное удаление:** `SoftDelete: true` поддерживает три
  режима фильтрации (`without` / `with` / `only`), встроенные структуры
  `SoftDeletes` и `SnapshotConcurrency()`; `ForceDelete: true` / `BulkForceDelete: true`
  открывают окончательное удаление уже помещённых в корзину записей под
  отдельной операцией `flint.OpForceDelete`.
- **Нативные связи модели:** запись `fields.Text("seller.name", "Продавец")`
  или to-many `stores.name` автоматически использует уже объявленную связь
  Laravel Go с батч-подгрузкой (`eager loading`), без дублирования ключей.
- **Оптимистичные блокировки:** `Concurrency: flint.Concurrency{RevisionColumn: "revision"}`
  защищает от потери правок при одновременном редактировании двумя операторами.
- **Изолированная бизнес-БД:** укажите `Connection` в `flint.Resource[T]`, чтобы
  создание, редактирование, валидация и хуки ресурса выполнялись в одной
  транзакции бизнес-БД, пока сессии и RBAC остаются в базе приложения.
- **Быстрый старт через CLI:** сгенерируйте заготовку из существующей модели:
  ```sh
  go run . flint:make:resource Product --model example.com/shop/models.Product --suggest
  ```

## Расширение ресурса

### 4-слойный жизненный цикл Eloquent CRUD

1. **Авторизация:** `flint.AuthorizeModel(flint.ModelPolicy[User, Product]{...})`
   адаптирует стандартные политики `go.laravel.com/auth` (`ViewAny`, `List`,
   `View(*T)`, `Create`, `Update(*T)`, `Delete(*T)`, `Restore(*T)`,
   `ForceDelete(*T)`, `Export`, `Import`). Для приложений без `access.Module`
   используйте `flint.AuthorizeOperations[T](ops, rules...)`.
2. **Валидация (полная и частичная):** `flint.ValidateForm` /
   `flint.ValidateRules` для полного create/update, и
   `flint.ValidatePatchForm` / `flint.ValidatePatchRules` в
   `ValidateUpdateWith` для независимых секций и пакетных правок (проверяются
   только изменённые поля при сохранении доступа к нетронутым полям).
3. **Отказ удаления и хуки жизненного цикла:** возвращайте
   `flint.DeleteDenied("причина")` из `ValidateDelete` для единого запрета
   HTTP 422 на обычное удаление, перенос в корзину, восстановление и
   окончательное удаление. Перенос в корзину и восстановление меняют
   `deleted_at` через `model.Update` (вызываются модельный хук `Updating(ctx)`
   и ресурсный `AfterCommit` с операцией `resource.Delete` / `resource.Restore`),
   а модельный хук `Deleting(ctx)` вызывается только при физическом удалении.
4. **Флаги операций:** `fields.CreateOnly()` и `fields.UpdateOnly()` плюс
   встраиваемые структуры `db:",embed"`.

В `flint.Resource[T]` декларативно подключаются:

- [Динамические права на поля](organization-fields.md) (`AuthorizeFields` / `AuthorizeRecordFields`).
- [Связи и менеджеры связей](relations.md) (`BelongsTo` с `+ Create`, `BelongsToMany` с редактируемыми `PivotFields`, `flint.Related`).
- [Поля, файлы и локализация](fields-and-files.md) (`KeyValue`, `Color`, `Markdown`, `Code`, `JSONRepeater`, `Tags`, `RichText`, загрузки и галереи).
- [Действия, пакетное редактирование, импорт/экспорт и аудит](actions-and-data.md) (`flint.Action`, `CommandEditor`, `BatchEdit`, CSV/XLSX, `History`).
- Формы по шагам, секции с независимым сохранением, live-валидация Precognition и реактивные черновики ([Формы ресурсов](resource-forms.md), [Реактивные формы и Precognition](reactive-and-precognition.md)).

## Масштабирование панелей с большим числом ресурсов

Каждый отдельный тип модели `T`, зарегистрированный через
`flint.Model(flint.Resource[T]{...})`, инстанцируется компилятором Go внутри
того пакета, в котором вызывается `flint.Model`. Если зарегистрировать 20–100+
разных моделей в одном пакете `bootstrap`, один процесс `compile` удерживает
в памяти промежуточное представление всех моделей одновременно, и пиковое
потребление RAM растёт примерно линейно с числом моделей в этом пакете.

Чтобы сохранить предсказуемое потребление памяти при сборке и быстрые
инкрементальные пересборки на крупных проектах:

1. **Разделите регистрации по доменным Go-пакетам** примерно по 5–8 моделей в
   каждом (например, `internal/admin/catalog`, `internal/admin/orders`,
   `internal/admin/crm`), возвращая из каждого пакета `[]flint.Registration` или
   готовый `flint.Module`:

   ```go
   // internal/admin/catalog/resources.go
   package catalog

   import "github.com/gratiflow/flint-go"

   func Registrations() []flint.Registration {
       return []flint.Registration{
           categories(),
           products(),
           collections(),
       }
   }
   ```

   В корневом пакете `bootstrap` соберите слайсы вместе и передайте в
   `flint.CRUD(...)`. Повторная регистрация одного и того же Go-типа модели
   (например, активные и архивные записи поверх одной структуры) переиспользует
   инстанциацию компилятора для этого типа.
2. **Сочетайте доменные пакеты с `go build -p=1` (или `-p=2`) на сборочных хостах с 2–4 ГиБ RAM.**
   Само по себе разбиение на пакеты снижает память одного процесса `compile`, но
   по умолчанию `go build` компилирует пакеты параллельно, складывая их пики
   памяти. Ограничение `-p=1` удерживает пик в пределах одного доменного пакета.
   На Go 1.27.5 и Laravel Go `v0.7.0` (`make bench-compile-memory`) сборка 22
   разных моделей снижается с **~3451 МиБ (~3,37 ГиБ)** в одном пакете до
   **~918 МиБ** при разбиении на 5 доменных пакетов с `go build -p=1`.
3. **Настройте экономичную Docker-сборку для собственного приложения.**
   - Для Go-only проектов без кастомных JS-экранов используйте предсобранный
     модуль `github.com/gratiflow/flint-go-assets/{react,vue}` — тогда этап
     Node.js в Docker вообще не нужен.
   - Если вы собираете кастомный фронтенд в том же Dockerfile, сериализуйте
     этап Node/Vite перед `go build`, чтобы оба компилятора не работали
     одновременно в памяти, и задайте `GOMAXPROCS=2`, `GOMEMLIMIT=1500MiB`
     (выше живого AST-хипа самого крупного пакета), `-p=1` и `-ldflags="-s -w"`.
     Готовый рабочий пример приведён в разделе
     [Low-memory Docker and Dokploy builds](../../examples/starter/README.md#low-memory-docker-and-dokploy-builds).
