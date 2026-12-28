# Как открыть ресурс через REST API

Пакет `github.com/gratiflow/flint-go/api` регистрирует выбранные операции в API-маршрутизаторе Laravel Go. Добавление ресурса в панель само по себе не открывает REST. В [Starter](../../examples/starter/bootstrap/resource_api.go) панель и API используют одно описание продавца.

## Запуск без панели

Подготовьте `laravel.Options`, драйвер БД и `flint.Resource` с ключом `products`. Для примера нужны целочисленная ревизия, редактируемое поле `stock` и доступное для поиска и сортировки поле `name`. В `Scope` ограничьте витрину опубликованными товарами, а партнёра его собственными строками. Аудиторию и владельца можно узнать через `api.PublicationName(ctx)` и `api.Current(ctx)`. В `Authorize` проверьте доступ к операции и записи, в обработчиках записи проверьте изменение данных.

```go
publications := []api.Publication{
    {
        Name: "storefront", Resource: "products", Path: "/shop/products",
        List: []string{"id", "name"}, Detail: []string{"name"},
        Guest: []api.Operation{api.List, api.Detail},
        Sorts: []string{"name"}, Filters: []string{resource.Search}, PageSize: 20,
    },
    {
        Name: "partner", Resource: "products", Path: "/partner/products",
        List: []string{"id", "name", "stock"}, Detail: []string{"stock"},
        Update: []string{"stock"},
        Authenticate: api.LaravelToken,
        Authorize: func(ctx context.Context, op api.Operation) error {
            scope := "stock:read"
            if op == api.Update {
                scope = "stock:write"
            }
            if auth.TokenCan(ctx, scope) {
                return nil
            }
            return resource.ErrForbidden
        },
    },
}
server, err := api.New(api.Config{
    Resources: []flint.Registration{flint.Model(products)},
    Publications: publications,
})
if err != nil {
    return err
}
options.Packages = append(options.Packages, server)
```

Передайте параметры приложению Laravel Go. Для запуска API не нужны административные маршруты, страницы Inertia, воркеры или клиентские сборки. Для совместного запуска зарегистрируйте панель отдельно. Маршруты сайта сохранятся. Чтобы убрать маршруты публикации, исключите её из конфигурации. См. [исполняемые примеры](../../api/http_test.go).

| Запрос | Как использовать |
| --- | --- |
| `GET /api/shop/products?search=tea&sort=-name&page=1&pageSize=10&fields=name` | Возвращает `items`, `page`, `pageSize` и `hasNext`. Фильтр `filter[status]=active` требует разрешения в ресурсе и публикации. |
| `GET /api/partner/products/42` | Возвращает `data` и текущую `revision` для записи с версией. |
| `PATCH /api/partner/products/42` | Передайте JSON `{"values":{"stock":8},"revision":"3"}`. При конфликте 409 перечитайте запись. |
| `POST` к коллекции с `Create` | Передайте JSON с `values`. В ответ придёт ID и при наличии ревизия. |
| `DELETE` к записи с `Delete: true` | Передайте ревизию в кавычках в заголовке `If-Match`. При успехе сервер вернёт 204. |

Пути задаются относительно префикса API Laravel. Для изменения и удаления нужна колонка ревизии. Функция `Respond` получает только разрешённые данные успешного ответа. Поиск и сортировка ограничены полями списка. Если доступ к полям определяется для каждой строки, компилятор отклонит сортировку и фильтры, чтобы запрос не раскрыл скрытые значения. Исключайте недоступные записи через SQL до пагинации. Отказ проверки отдельной строки закрывает страницу целиком.

По умолчанию API и менеджер публикаций используют лимит 25 строк на страницу. Для каждой аудитории задайте `Publication.PageSize`. Размер страницы таблицы в админке не влияет на лимит выданного ключа.

## Личные API-токены независимых администраторов и пользователей Laravel Go

Для пользователей хоста настройте `auth.Session[models.User]{}`, `m.Tokens = true` и миграцию Laravel для `personal_access_tokens`. Функция `api.LaravelToken` требует токен, проверенный штатным обработчиком. Браузерной сессии недостаточно. Выданные токены, срок, разрешения и отзыв остаются в Laravel Go. Проверяйте текущие права владельца и доступ к объекту в политиках приложения.

Для независимых администраторов добавьте модуль в панель вместе с `adminauth.Module`, настройками и контролем доступа. При собственной проверке прав укажите `Management.Authorize`. Для одного личного раздела опустите `Management`.

```go
scopes := []apitokens.Scope{{Key: "catalog:read", Label: "Read catalog"}}
personal := apitokens.IndependentModule(apitokens.Config{
    Scopes: scopes, Management: &apitokens.ManagementConfig{},
})
```

Выполните миграции хоста и пересоберите клиенты. Если панель работает в том же процессе, укажите `Authenticate: api.Bearer(panel.VerifyAdminToken)` и `BindAccess: panel.BindResourceAccess` для проверки актуальных прав. В `Authorize` проверьте разрешение токена. В отдельном процессе оберните вызов `apitokens.VerifyAdminToken(ctx, raw, verifier)` в `api.Bearer`. В `apitokens.AdminVerifier` укажите тот же префикс таблиц, политику безопасности, разрешения и функцию проверки актуального допуска. Чтобы подключить собственные права, используйте `api.WithAccess` в `BindAccess`. Для моделей с областями доступа RBAC обязательно решение о правах. Сохраняйте источник и ID владельца вместе.

Для выпуска или отзыва своего токена откройте **Настройки → Личные настройки → API-токены**. Токен администратора получает конкретные разрешения и конечный срок. Подтвердите действие текущим паролем и при необходимости вторым фактором либо повторным входом через поддерживаемый SSO. Скопируйте секрет при выпуске. В настройках проекта отдельно доступны метаданные и отзыв токенов администраторов и [пользователей хоста](host-application.md). Менеджер не может выпустить секрет за другого пользователя. Отключение экранов сохраняет данные и маршруты хоста.

![Создание личного токена в React](../starter-api-tokens-react.png)

![Управление токенами администраторов в Vue](../starter-admin-api-tokens-vue.png)

Для гостевого доступа явно укажите операции в `Guest`. Чтобы принимать обращения без чтения чужих данных, включите только `Create` и перечислите разрешённые поля. При наличии заголовка `Authorization` API всегда требует аутентификацию. Если хост принимает и другие учётные данные, укажите в `HasCredentials`, как обнаружить их присутствие, включая пустые и некорректные значения. Например, верните `len(r.Header.Values("X-API-Key")) > 0`. В `Authenticate` проверьте значение и отклоните неоднозначный запрос. При ошибке аутентификации гостевой доступ исключён. Если Laravel уже определил пользователя, подтверждённый владелец должен совпадать с ним и по каталогу, и по ID. Если задана `Authorize`, она проверит и гостя. Лимиты частоты запросов задаёт хост.

## Сервисные ключи для интеграций

Создайте сервисного клиента, если интеграции нужен доступ независимо от учётной записи сотрудника или пользователя сайта. У клиента может быть несколько именованных ключей. При замене секрета ID ключа сохраняется.

Для управления клиентами, выпуска и проверки ключей и записи результатов операций Flint использует [github.com/assurrussa/api v0.2.0](https://github.com/assurrussa/api/blob/v0.2.0/docs/README.ru.md). У адаптера PostgreSQL из этого пакета собственный пул и миграции. Адаптер Flint `api/keystore` работает через основное соединение Laravel Go из контекста вызова и создаёт свои таблицы в SQLite, PostgreSQL или MySQL. Перенос данных из существующих таблиц исходного пакета нужно спланировать отдельно. Хранилище можно передать напрямую менеджеру из пакета. Дополнительный модуль `api/servicekeys` подключает аутентификацию Resource API, правила ротации и экран настроек.

Импортируйте `github.com/assurrussa/api` как `keys`, а также `github.com/gratiflow/flint-go/api/keystore` и `github.com/gratiflow/flint-go/api/servicekeys`. Добавьте этот код перед `api.New` в первом примере. В политике доступа к строкам модели учтите публикацию `inventory` и ID разрешённых клиентов.

```go
store, err := keystore.New(keystore.Config{})
if err != nil {
    return err
}
options.Migrations = append(options.Migrations, store.Migration())
svc, err := servicekeys.New(store, servicekeys.Config{
    Keys: keys.Config{
        Scopes: []string{"catalog:read"},
        DefaultTTL: 24 * time.Hour, MaxTTL: 90 * 24 * time.Hour,
    },
})
if err != nil {
    return err
}
publications = append(publications, api.Publication{
    Name: "inventory", Resource: "products", Path: "/inventory/products",
    List: []string{"id", "name"}, Authenticate: svc.Authenticate,
    Authorize: func(ctx context.Context, op api.Operation) error {
        caller, ok := api.Current(ctx)
        if ok && op == api.List && slices.Contains(caller.Scopes, "catalog:read") {
            return nil
        }
        return resource.ErrForbidden
    },
})
```

Выполните миграции хоста до приёма запросов. Укажите одинаковый префикс таблиц (по умолчанию `flint_`), базу и каталог разрешений во всех процессах. После завершения запросов и заданий вызовите `svc.Close()`. Сервис сам не запускает планировщик. Если заменяете `servicekeys.Store`, сохраняйте результат операции, изменение ключа и правила ротации в одной транзакции.

Передавайте один заголовок `Authorization: Bearer`. При каждом запросе сервис обращается к основной базе. Действуют только разрешения, общие для ключа, клиента и текущего каталога в Go. Пространство имён владельца — `flint-service`, идентификатор — ID клиента. Для управляемой публикации уполномоченный оператор явно вызывает `manager.Enroll(ctx, "inventory", servicekeys.Identity(cred))`, получив ключ из доверенного источника через `svc.Manager().Credential`. При ротации доступ сохраняется. Сам по себе выпуск ключа не открывает управляемую публикацию.

### Управление ключами с панелью и без неё

В доверенной команде хоста вызовите `svc.Manager().CreateClient`, затем `svc.Manager().IssueOnce(ctx, operationID, request)`. В `keys.IssueRequest` укажите ID клиента, название и разрешения. Если `Issued != nil`, сразу сохраните `Issued.Token` в хранилище секретов интеграции. Исключите секрет из журналов, заданий очереди и уведомлений.

Если в панели включены настройки, добавьте модуль к существующему набору. Он работает с независимым входом и с авторизацией сотрудников через хост.

```go
modules = append(modules, svc.Module(authorizeServiceKeys))
panel := flint.New(panelConfig, modules...)
options.Packages = append(options.Packages, panel)
```

В `authorizeServiceKeys(context.Context, servicekeys.Permission) error` проверьте права оператора. Для чтения требуется `servicekeys.View`, для изменений — одновременно `View` и `Manage`. При отказе верните `resource.ErrForbidden`. Подключите сборку React или Vue со страницей `Flint/Settings/ServiceKeys`. Для экрана задайте `MaxTTL` не меньше суток.

1. Откройте **Настройки → Настройки проекта → Сервисные ключи** и выберите **Создать клиента**.
2. Выберите разрешения клиента и нажмите **Выпустить ключ**. Укажите название, разрешения и срок действия в целых днях. Скопируйте секрет до закрытия окна.
3. Нажмите **Заменить ключ** для ротации. Переведите интеграцию на новый секрет до подтверждения. Отключение клиента приостанавливает доступ и отменяет неподтверждённые версии. После включения снова заработают только действующие неотозванные ключи. Отзыв ключа навсегда отключает все его версии.

![Ключ Warehouse ожидает подтверждения в тестовом приложении на React](../service-keys-react.png)

Чтобы убрать маршруты панели, исключите `svc.Module`. API, команды хоста и сохранённые ключи останутся доступными.

## Ротация сервисных ключей и восстановление после сбоев

Вызовите `svc.Rotate(ctx, job)`, передав в `servicekeys.Job` стабильный `OperationID`, идентификатор `CredentialID` и текущее поколение `Generation`. По умолчанию сервис ждёт подтверждения оператора или доверенного хоста до 24 часов. Сразу после подтверждения предыдущая версия перестаёт действовать. Без подтверждения новая версия отменяется. Укажите `Plan: rotationPlan` в `servicekeys.Config`, чтобы выбирать политику каждой интеграции по `cred.ClientID`.

```go
func rotationPlan(_ context.Context, cred keys.Credential) (servicekeys.Plan, error) {
    return servicekeys.Plan{
        Policy: keystore.Policy{
            Strategy: keystore.OnConfirmation, Confirmation: keystore.FirstSuccess,
            Timeout: time.Hour, Fallback: keystore.Grace, Extension: 15 * time.Minute,
        },
        Overlap: 10 * time.Minute,
    }, nil
}
```

| Выбор | Поведение |
| --- | --- |
| `OnConfirmation` или `OnIssue` | Срок совместной работы версий отсчитывается от подтверждения или выпуска. При `OnIssue` длительность `Overlap` должна покрывать `Timeout + Extension`. Исходный срок действия предыдущей версии не продлевается. |
| `Operator`, `Host` или `Explicit` | Подтверждает оператор в панели, проверенный хост через `svc.Confirm(ctx, operationID, versionID)` или любой из них. Хост сам проверяет источник подтверждения. |
| `Immediate` | Переключение при выпуске без подтверждения. Выберите `OnIssue` и нулевой срок ожидания. Старый ключ перестанет работать после периода совместной работы, даже если доставка не удалась. Прямой вызов исходного пакета без `WithRotation` сохраняет это поведение. |
| `FirstSuccess` | Ротация подтверждается после разрешённой операции Resource API с новой версией и ответом 2xx. Используйте готовый JSON-ответ или встроенный ответ 204. Проверка ключа сама по себе, файлы, потоки, собственный ответ с телом `nil` и слишком большие cookie оставляют ротацию в ожидании. |
| `Rollback`, `Grace` или `Custom` | Отменить ротацию по таймауту, продлить срок подтверждения или выделить дополнительное время для решения хоста через `Decide`. В двух последних случаях нужна положительная длительность продления. Неподтверждённый ключ перестаёт действовать в предельный срок или раньше по истечении срока ключа, даже без воркера. |

Пустой `Plan` по умолчанию ожидает подтверждение 24 часа. Для других правил с подтверждением задайте положительный `Timeout`. Штатный драйвер SQLite начинает транзакции в режиме immediate. Сохраните это свойство при замене драйвера.

Хост может запускать `svc.Tick(ctx)` по расписанию для вызова `Sweep` и выполнения заданий из `Schedule`. При настройке `Schedule` обязательна функция `Deliver`. Для одного задания очереди используйте `svc.Dispatch`. Доставка и подтверждение выполняются отдельно. `Notify` передаёт метаданные событий. После сбоя проверяйте сохранённое состояние операции и ротации.

Вызывайте `Dispatch`, `Tick` и `Sweep` вне транзакции. Внутри неё они возвращают `keys.ErrConflict`. При ручной ротации и подтверждении уведомления ждут фиксации внешней транзакции. Обработчики доставки и принятия решений должны учитывать отмену контекста. Уведомление может потеряться или прийти повторно. Определяйте повторы по операции, типу события и состоянию.

Для `FirstSuccess` добавляйте middleware, способные заменить ответ, в конец стека Laravel, чтобы наблюдатель пакета API видел итоговый ответ. Если добавляете глобальный middleware в начало стека, вызовите `api.ObserveResponses(m)` в конце настройки middleware хоста. Меняйте ответ на месте. При замене объекта ответа даже на другой успешный ответ ротация продолжит ждать подтверждения. Сигнал означает, что приложение сформировало успешный ответ. Он не гарантирует доставку по сети и переход всех экземпляров клиента на новую версию. Для нескольких экземпляров лучше выбрать явное подтверждение.

- **Потерян ответ.** Вызовите `svc.Manager().Operation(ctx, operationID)` или повторите запрос с тем же ID и поколением. При отсутствии записи операция ещё может выполняться. Повтор возвращает только сведения об операции. Если секрет утерян, отзовите непригодный ключ или отмените ожидающую ротацию перед выпуском замены.
- **Ошибка доставки.** При `servicekeys.ErrDelivery` результат доставки неизвестен. Проверьте `store.Rotation(ctx, operationID)` и состояние интеграции. Доверенный хост может отменить неподтверждённую версию через `store.Resolve(ctx, operationID, versionID, keystore.Cancel)`. Повтор операции не доставит секрет заново.
- **Срок ротации истёк.** Вызовите `svc.Sweep(ctx)` или нажмите **Отменить просроченную ротацию** после наступления предельного срока. У ключа может быть только одна незавершённая ротация. Перед следующей ротацией перечитайте поколение ключа. При отмене оно не уменьшается.

## Делегированный доступ через OAuth

Подключите `github.com/gratiflow/flint-go/api/delegation`, когда пользователь разрешает приложению действовать от своего имени. Ресурс видит владельца, а у приложения есть отдельный идентификатор. Действуют только разрешения, общие для согласия, зарегистрированного клиента и текущих прав пользователя. В `Authorize` проверьте запрошенную операцию. Сам по себе доступ к REST API не даёт права входить в панель.

### Согласие на стороне хоста

Подключаемый сервер поддерживает заранее зарегистрированные публичные клиенты с кодом авторизации и [PKCE S256](https://www.rfc-editor.org/rfc/rfc7636.html). Динамической регистрации, implicit grant и refresh-токенов нет. Добавьте этот фрагмент в первый пример перед `api.New`. Дополните политику строк модели для новой публикации.

```go
cfg := delegation.Config{
    Issuer: "https://login.example.org", Audience: "catalog",
    Clients: []delegation.Client{{
        ID: "reader", Name: "Reader", Scopes: []string{"catalog:read"},
        RedirectURIs: []string{"https://reader.example.org/callback"},
    }},
    Rights: currentRights,
}
ledger, err := delegation.NewStore("")
if err != nil {
    return err
}
issuer, err := delegation.NewServer(cfg, ledger)
if err != nil {
    return err
}
options.Migrations = append(options.Migrations, ledger.Migration())
options.Packages = append(options.Packages, issuer.Routes(delegation.Authorization{
    Owner: signedInOwner, Render: renderConsent,
}))
publications = append(publications, api.Publication{
    Name: "delegated", Resource: "products", Path: "/reader/products",
    List: []string{"id", "name"}, Authenticate: issuer.Authenticate,
    Authorize: func(ctx context.Context, op api.Operation) error {
        id, ok := api.Current(ctx)
        if ok && op == api.List && delegation.ClientID(ctx) == "reader" &&
            slices.Contains(id.Scopes, "catalog:read") {
            return nil
        }
        return resource.ErrForbidden
    },
})
```

Во всех процессах используйте одинаковые издатель, аудиторию, каталог клиентов и основную базу. Выполните миграцию на хосте. Отдельному процессу API достаточно `issuer.Authenticate` в публикации. Опустите там `issuer.Routes`. Включите HTTPS, настройте лимиты запросов, исключите токены и параметры обратного вызова из журналов и следуйте [рекомендациям по безопасности OAuth](https://www.rfc-editor.org/rfc/rfc9700.html).

- `signedInOwner(*web.Request) (flint.Principal, error)` определяет владельца по проверенной сессии браузера. Верните `api.ErrUnauthenticated`, чтобы вызвать подключённый обработчик `Login` на GET. Для независимых аккаунтов верните проверенного владельца в соответствующем пространстве имён. Сохраните область действия cookie независимой сессии. При необходимости выберите `Authorization.Prefix` внутри защищённого пути.
- `currentRights(context.Context, flint.Principal) (delegation.Rights, error)` проверяет активность учётной записи и её делегируемые права при каждом обращении. Для отключённой записи верните `delegation.ErrInvalidGrant`. При отключении или замене измените сохранённое поколение `Epoch`. Тогда после восстановления потребуется новое согласие. Передавайте ошибки хранилища, чтобы при сбое доступ закрывался.
- `renderConsent(*web.Request, delegation.Prompt) *web.Response` показывает приложение, аудиторию, права и явный выбор между согласием и отказом. Без обработчика вернётся JSON. Содержимое запроса доступно только владельцу. Для управляемых публикаций подключите `OnConsent` и вызовите `manager.Enroll` с контекстом уполномоченного оператора и `delegation.Identity(grant)` до передачи кода клиенту. Если регистрация не удалась, запрос согласия придётся повторить с начала. Не давайте пользователю права оператора ради подтверждения.

| Маршрут | Что делает хост или клиент |
| --- | --- |
| `GET /oauth/authorize` | Передайте `response_type=code`, `client_id`, точный `redirect_uri`, разрешения `scope` через пробел, новый непредсказуемый `state` из 8–1000 видимых символов ASCII, `code_challenge` и `code_challenge_method=S256`. Зарегистрируйте HTTPS-адрес возврата. Для нативного приложения допустим точный локальный IP-адрес loopback по HTTP. |
| `POST /oauth/authorize` | Сохраните веб-защиту CSRF. Отправьте форму с `requestId`, `allow=true` или `allow=false` и `_token` либо JSON с логическим значением и заголовком CSRF. Браузер перейдёт по ответу 303 на зарегистрированный адрес. Проверьте `state` и `iss` перед обработкой кода или отказа `access_denied`. |
| `POST /oauth/token` | Отправьте форму с `grant_type=authorization_code`, `client_id`, `redirect_uri`, `code` и `code_verifier`. Для Go укажите `oauth2.AuthStyleInParams`. В ответ придёт Bearer-токен. Подтверждённая повторная попытка обмена действующего кода отзывает этот токен. |
| `GET /oauth/connections` | Получите список подключений текущего владельца с разрешениями и сроками действия. |
| `POST /oauth/revoke` | Передайте `{"clientId":"reader"}` с CSRF. Со следующего запроса приложение потеряет доступ. Система также отменит его ожидающие подтверждения и коды. Подключения других пользователей и приложений сохранятся. |

По умолчанию запрос согласия действует пять минут, код одну минуту, токен один час. Настройте `ConsentTTL`, `CodeTTL` (до десяти минут) и `TokenTTL`. Вызывайте `ledger.Prune(ctx, now, limit)` порциями по 1–1000 записей. Обменивайте код вне транзакций хоста, чтобы отказ при повторном обмене не откатил отзыв. При смене владельца приложения выдайте ему новый ID. См. [тесты согласия](../../api/delegation/flow_test.go) и [проверку отдельного API](../../api/delegation/process_test.go).

## Внешний провайдер OAuth и проверка токенов

Оставьте вход, решение пользователя и выборочный отзыв у провайдера. В той же конфигурации `cfg` задайте его издателя, аудиторию, клиентов и локальные права. Пропустите встроенный сервер, его маршруты и миграцию. Укажите `verifier.Authenticate` вместо `issuer.Authenticate`. Встроенный адаптер [RFC 7662](https://www.rfc-editor.org/rfc/rfc7662.html) обращается по HTTPS и использует Basic для аутентификации клиента.

```go
provider, err := delegation.NewIntrospection(delegation.IntrospectionConfig{
    Endpoint: "https://login.example.org/introspect",
    Issuer: cfg.Issuer, Audience: cfg.Audience,
    ClientID: resourceServerID, ClientSecret: resourceServerSecret,
    Resolve: resolveAccount,
})
if err != nil {
    return err
}
verifier, err := delegation.NewVerifier(cfg, provider)
if err != nil {
    return err
}
```

Принимайте активные токены доступа с `token_type=Bearer`, `iss`, `sub`, `client_id`, `aud`, `scope` и `exp`. Адрес проверки должен отклонять другие виды токенов. В `resolveAccount(context.Context, delegation.IntrospectionClaims) (delegation.IntrospectionIdentity, error)` сопоставьте издателя и субъект с локальным владельцем. Верните его поколение **на момент выдачи** и стабильный уникальный идентификатор разрешения, по умолчанию `jti`. Для неизвестных разрешений верните `delegation.ErrInvalidGrant`. Если провайдер использует другой контракт, передайте свой `delegation.Provider` в `delegation.NewVerifier`. Каждый запрос проверяет ответ провайдера и актуальные права. При сбое доступ закрыт. См. [изолированный тест провайдера](../../api/delegation/external_test.go).

Для отключения делегирования уберите обработчики проверки, публикации и маршруты издателя. Сохраните журнал. До повторного включения отзовите ненужные подключения. Личные токены и сервисные ключи работают независимо.

## Управление публикациями из панели

Для настройки в коде опустите `Settings`. Для управления из панели импортируйте `github.com/gratiflow/flint-go/api/settings` и передайте обоим процессам одни и те же декларации.

```go
manager, err := settings.New(settings.Config{
    Publications: publications,
    Editable: map[string][]string{
        "storefront": {settings.Disabled, settings.List, settings.PageSize},
    },
    Authorize: authorizeManagers,
})
if err != nil {
    return err
}
options.Migrations = append(options.Migrations, manager.Migration())
```

После миграций вызовите `manager.Seed(ctx)` из доверенной команды и проверьте ошибку. Добавьте `manager.Resource()` к CRUD-ресурсам панели. Передайте `Settings: manager.Settings` в `api.New`. В примере уполномоченный администратор может отключить витрину, сократить набор полей и снизить размер страницы. Для изменений из Go с проверкой ревизии используйте `manager.ReadForUpdate` и `manager.Update`. См. [примеры настройки](../../api/settings/README.md).

Для запросов с токеном к управляемой публикации укажите `Grant: manager.Grant` в `api.Config`. При выпуске ключа или явном подключении к API уполномоченный оператор вызывает `manager.Enroll(ctx, name, identity)`. Проверенная учётная запись включает владельца и `CredentialID`. Адаптеры персональных токенов `api.LaravelToken` и `api.Bearer` получают идентификатор через `api.BearerID(raw)`. Не сохраняйте исходный секрет. Подключение фиксирует максимальные права ключа. Расширение настроек их не увеличивает. Для отзыва вызовите `manager.RevokeGrant`. Гостевые операции используют действующую публичную политику.

API читает сохранённые правила при каждом обращении. Отсутствие управляемой записи или сбой хранилища закрывает доступ. Сохранённые ограничения и `Identity.Restrictions` могут лишь сузить декларацию Go. Значение nil наследует ограничения, пустой список ничего не разрешает. Чтобы убрать экран, сохранив правила, оставьте чтение настроек в API. Для своего хранилища передайте функцию `api.Config.Settings`.

## Необязательное кэширование прав

По умолчанию API проверяет права при каждом обращении. Следующий запрос в другом процессе учитывает сохранённые ограничения даже при потере уведомления. Если допустима задержка отзыва, создайте экземпляр `github.com/gratiflow/flint-go/api/cache` для каждой публикации. Выберите `cache.ARC`, `cache.RCU` или `cache.Custom`. Подключите чтение настроек, проверку выданных разрешений для управляемых ключей и функцию проверки прав с самой ранней отметкой их получения. Назначьте `publication.Decide = decisions.Decide`, при остановке вызовите `decisions.Close()`. Функции `Authenticate` и `Authorize` продолжают работать на каждом запросе.

Время `MaxAge` отсчитывается от самой ранней проверки во всей цепочке. Если абсолютный срок истекает раньше, действует он. Если срок вышел и источник недоступен, запрос будет отклонён. Уведомление об отзыве может сократить задержку. Уже запущенная операция может завершиться.

В [примере настройки кэша](../../api/cache/README.md) описаны время действия решений и требования к собственному хранилищу.
