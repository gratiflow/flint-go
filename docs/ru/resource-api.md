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

Для гостевого доступа явно укажите операции в `Guest`. Чтобы принимать обращения без чтения чужих данных, включите только `Create` и перечислите разрешённые поля. Неверные учётные данные не дают гостевого доступа. Если задана `Authorize`, она проверит и гостя. Лимиты частоты запросов задаёт хост.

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

Для запросов с токеном к управляемой публикации укажите `Grant: manager.Grant` в `api.Config`. При выпуске ключа или явном подключении к API уполномоченный оператор вызывает `manager.Enroll(ctx, name, identity)`. Проверенная учётная запись включает владельца и `CredentialID`. Оба адаптера получают идентификатор через `api.BearerID(raw)`. Не сохраняйте исходный секрет. Подключение фиксирует максимальные права ключа. Расширение настроек их не увеличивает. Для отзыва вызовите `manager.RevokeGrant`. Гостевые операции используют действующую публичную политику.

API читает сохранённые правила при каждом обращении. Отсутствие управляемой записи или сбой хранилища закрывает доступ. Сохранённые ограничения и `Identity.Restrictions` могут лишь сузить декларацию Go. Значение nil наследует ограничения, пустой список ничего не разрешает. Чтобы убрать экран, сохранив правила, оставьте чтение настроек в API. Для своего хранилища передайте функцию `api.Config.Settings`.

## Необязательное кэширование прав

По умолчанию API проверяет права при каждом обращении. Следующий запрос в другом процессе учитывает сохранённые ограничения даже при потере уведомления. Если допустима задержка отзыва, создайте экземпляр `github.com/gratiflow/flint-go/api/cache` для каждой публикации. Выберите `cache.ARC`, `cache.RCU` или `cache.Custom`. Подключите чтение настроек, проверку выданных разрешений для управляемых ключей и функцию проверки прав с самой ранней отметкой их получения. Назначьте `publication.Decide = decisions.Decide`, при остановке вызовите `decisions.Close()`. Функции `Authenticate` и `Authorize` продолжают работать на каждом запросе.

Время `MaxAge` отсчитывается от самой ранней проверки во всей цепочке. Если абсолютный срок истекает раньше, действует он. Если срок вышел и источник недоступен, запрос будет отклонён. Уведомление об отзыве может сократить задержку. Уже запущенная операция может завершиться.

В [примере настройки кэша](../../api/cache/README.md) описаны время действия решений и требования к собственному хранилищу.
