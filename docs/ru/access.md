# Роли, права и предпросмотр роли

Когда собственной политики `Authorize` перестаёт хватать и нужно назначать
роли сотрудникам прямо из админки, подключите встроенный модуль `access.Module(...)`.

## Подключение `access.Module`

<!-- source: testdata/docs/guides/guides.go | func AccessPanel -->
```go
func AccessPanel(cfg flint.Config) *flint.Panel {
    return flint.New(cfg, flint.Shell(
        adminauth.Module(),
        access.Module(access.Config{Administrators: true}),
        flint.RolePreview(),
    )...)
}
```

- `access.Module(...)` добавляет таблицы ролей, назначений и экран управления
  ролями `/admin/access`. Флаг `Administrators: true` включает каталог
  администраторов (с мягким удалением, немедленным отзывом сессий и запретом
  удаления любого действующего владельца, пока статус владельца не снят отдельно).
- `flint.RolePreview()` включает опциональный режим безопасного предпросмотра
  панели глазами выбранной роли.

Для существующего сайта с хост-логином выдайте права первому менеджеру ролей
командой Artisan:

```sh
go run . flint:admin:access:bootstrap laravel 1
```

## Использование разрешений в маршрутах и ресурсах

Права доступа регистрируются автоматически из объявлений модулей:

```go
routes := flint.Prefix("/sales",
    flint.GetGrid("/", listSales).Menu("sales", "Продажи"),
    flint.Post("/export", exportSales).Can("sales.export").API(),
).Can("sales.view")
```

Внутри Go-обработчика проверяйте разрешение через `flint.Can(r.Context(), "sales.export")`
(или `flint.CheckPermission(r.Context(), "sales.export")`, если нужно различать отказ и
недоступность сервиса прав).

### Гранулярные права `Access`, стартовые роли и UI

Полное зонтичное право `access.Manage` (`access.manage`) сохранено. Для
делегирования отдельных операций без полной передачи управления правами
доступны раздельные ключи из пакета `access`:

| Константа | Ключ разрешения | Что разрешает |
| --- | --- | --- |
| `access.AdministratorsView` | `access.administrators.view` | Просмотр списка администраторов. |
| `access.AdministratorsCreate` | `access.administrators.create` | Отправка и повторная отправка приглашений. |
| `access.AdministratorsUpdate` | `access.administrators.update` | Изменение отображаемого имени не-владельцев. |
| `access.AdministratorsDelete` | `access.administrators.delete` | Перенос не-владельцев в корзину и восстановление. |
| `access.AssignmentsManage` | `access.assignments.manage` | Назначение и снятие ролей (включая управление прямо в карточке роли). |
| `access.RolesView` | `access.roles.view` | Просмотр ролей и их прав. |
| `access.RolesManage` | `access.roles.manage` | Создание, правка и удаление ролей в пределах собственных прав. |

Все SQL-замки каталога, корзина администраторов и шаги приглашений проверяют
анти-эскалацию: нельзя создать, изменить или назначить роль с правами шире
собственных, а также изменять или удалять владельца, самого себя, последнего
глобального менеджера или сотрудника с более широкими правами.

Со встроенным хранилищем `access.Config{SeedStarterRoles: true}` создаёт
роли `administrator`, `editor` и `viewer` при начальной настройке, только
если каталог ролей пуст. Когда набор модулей подключает Access автоматически,
эта опция включена. Отключить её можно через `flint.WithoutStarterRoles()`.
Если передаёте `flint.WithAccess(cfg)` и хотите создать стартовые роли,
установите `cfg.SeedStarterRoles` явно. Менять состав участников можно в карточке роли.

### Как проверить шаблон прав

При создании или изменении роли на странице **Доступ → Роли** выберите шаблон.
Сначала проверьте, какие права будут добавлены, сняты и сохранены.
**Применить шаблон** меняет только доступные для редактирования права в черновике.
**Закрыть** оставляет выбор прежним. Можно изменить отдельные права вручную
или нажать **Очистить**. При нажатии **Сохранить** сервер снова проверит каталог
и ваши полномочия. Назначение роли участникам выполняется отдельно.

Встроенные шаблоны используют те же наборы прав, что и стартовые роли.
Оператор видит только права, которые может выдать. Пустые шаблоны скрыты.

| Шаблон | Стартовая роль | Зарегистрированные права |
|---|---|---|
| Только чтение | `viewer` | Просмотр списка записей каждого ресурса |
| Редактор ресурсов | `editor` | Просмотр списка, создание, изменение и экспорт записей |
| Администратор команды | `administrator` | Права редактора, удаление, восстановление и импорт записей, а также системные права ниже |

В список системных прав входят `access.administrators.view`,
`access.administrators.create`, `access.administrators.update`,
`access.assignments.manage`, `access.roles.view`, `access.preview`,
`appearance.update`, `queues:view`, `workflows:view`, `audit.view`,
`health:view` и `flint.inspector.view`. Учитываются только зарегистрированные
операции. Права приложения, например `reports.update`, можно выбрать вручную.

Чтобы предложить свои шаблоны, передайте такую конфигурацию в
`access.Module(cfg)` или `flint.BaseModules(flint.WithAccess(cfg))`.

```go
cfg := access.Config{
    Permissions: []string{"articles.review", "articles.publish", "tickets.view"},
    PermissionTemplates: []access.PermissionTemplate{
        {ID: "publishing", Label: "Проверка и публикация", Keys: []string{"articles.review", "articles.publish"}},
        {ID: "support", Label: "Служба поддержки", Keys: []string{"tickets.view"}},
    },
}
```

Шаблоны приложения не регистрируют права и не создают роли. Нужны уникальный
ID в формате идентификатора роли (кроме `readonly`, `editor` и `team-admin`),
непустая подпись и хотя бы один зарегистрированный ключ без повторов.
При ошибке конфигурации панель не зарегистрируется. Если оператор потеряет
хотя бы одно из указанных прав, шаблон исчезнет целиком. Оба клиента переводят
названия встроенных шаблонов и показывают подписи приложения как есть.

Обновляйте модуль Go и клиентские сборки React или Vue вместе. Старые клиенты
подбирают права по именам ключей. Новый клиент со старым сервером сохраняет
ручной выбор и сброс. Обновление оставляет сохранённые роли без изменений.
Проверьте их состав, если прежние шаблоны могли добавить лишние права.

## Области действия (`AccessScopes` и `AccessScopeQuery`)

Роль можно назначать как глобально, так и в рамках конкретной области (например,
магазина, филиала или организации). Чтобы списки и операции ресурса проверяли
область действия до пагинации и подсчёта итогов, укажите пару функций на
ресурсе:

```go
AccessScopes: func(_ context.Context, row Order) ([]access.ScopeRef, error) {
    return []access.ScopeRef{{Kind: "org", ID: strconv.FormatInt(row.OrganizationID, 10)}}, nil
},
AccessScopeQuery: func(_ context.Context, grants []access.ScopeRef) (*db.Query, error) {
    ids := make([]string, 0, len(grants))
    for _, g := range grants {
        if g.Kind == "org" {
            ids = append(ids, g.ID)
        }
    }
    return db.Table("orders AS s").
        WhereColumn("s.id", "=", "orders.id").
        WhereIn("s.organization_id", ids), nil
},
```

При попытке перенести запись в другую область сервер проверяет права на обе
области — исходную и целевую — внутри одной транзакции.

Ниже показан компилируемый пример проверки принадлежности события журнала
конкретной организации из `testdata/docs/orders/orders.go`:

<!-- source: testdata/docs/orders/orders.go | func scope -->
```go
func scope(id int64) string { return "organization/" + strconv.FormatInt(id, 10) }

// A direct journal read checks the original scope and current order ownership.
func orderJournal(current func(context.Context) Membership) *audit.Journal {
    type subject struct{ org, id int64 }
    visible := laravel.OnceFor(func(ctx context.Context, s subject) (bool, error) {
        return model.Query[Order]().WhereEq("organization_id", s.org).WhereEq("id", s.id).Exists(ctx)
    })
    return audit.New(audit.Config{Authorize: func(ctx context.Context, event audit.Entry) error {
        m := current(ctx)
        id, err := strconv.ParseInt(event.RecordID, 10, 64)
        if err != nil || !m.valid() || event.Resource != "orders" || event.Scope != scope(m.OrganizationID) {
            return audit.ErrForbidden
        }
        ok, err := visible(ctx, subject{m.OrganizationID, id})
        if err != nil {
            return err
        }
        if !ok {
            return audit.ErrForbidden
        }
        return nil
    }})
}
```

## Предпросмотр роли (Role Preview)

`flint.RolePreview()` позволяет администратору временно посмотреть панель так,
как её видит выбранная роль:

- **Строго read-only:** любая запись (POST/PUT/PATCH/DELETE), действия строк и
  формы мутаций блокируются на сервере; баннер сверху предлагает только кнопку
  **Выйти** (переключение на другую роль доступно после выхода).
- **Без имперсонации:** предпросмотр сужает решение RCU текущего запроса и не
  подменяет личность администратора.
- **Безопасные GET-middleware:** пользовательские middleware на GET-маршрутах
  пропускаются в предпросмотре только если хост явно пометил их через
  `flint.AllowInPreview(guard)`.

Полные детали аудита ролей, репликации и миграции — в [английском руководстве](../access.md).
