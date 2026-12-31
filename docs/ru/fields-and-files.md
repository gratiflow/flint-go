# Поля, фильтры, файлы и локализация

Пакет `github.com/gratiflow/flint-go/resource/fields` предоставляет декларативный
набор полей с единой серверной валидацией и готовыми контролами для React 19 и
Vue 3.5. Только поля с явной опцией `fields.Editable()` принимают значения на
запись.

## Расширенные структурированные поля

Помимо базовых `Text`, `Textarea`, `Integer` (с опцией `fields.Currency`), `Decimal`, `Boolean`,
`Date`, `DateTime`, `Select`, `MultiSelect`, `Slug` и `Rating`, Flint включает
готовые поля для сложных данных:

| Конструктор | Назначение и опции |
| --- | --- |
| `fields.KeyValue` | Редактор пар ключ–значение (`map[string]string`). Опции: `fields.MaxPairs`, `fields.KeyValueLabels`, `fields.KeyValuePlaceholders`. |
| `fields.Color` | Выбор цвета с нормализацией `#rrggbb` и серверной проверкой HEX-формата. |
| `fields.Markdown` | Лениво подгружаемый Markdown-редактор с переключением предпросмотра (0 КБ в холодном бандле списков и простых форм). |
| `fields.Code` | Лениво подгружаемый редактор кода (`fields.CodeLanguage`, `fields.CodeLineNumbers`, `fields.CodeRows`). |
| `fields.JSONRepeater` | Повторяемый массив объектов в одной JSON-колонке (`fields.MinItems`, `fields.MaxItems`, `fields.RepeaterReorderable`, `fields.RepeaterAddLabel`). |
| `fields.Tags` | Свободный ввод тегов в JSON-массив (`fields.TagSuggestions`, `fields.MaxTagLength`, `fields.MaxItems`). |
| `fields.Password` | Строго write-only секрет (`Read: false`, исключён из History/Export/BatchEdit/MCP) с режимом `keep-on-blank` на обновлении и флагом `hasSavedValue`. |
| `fields.JSONObject[Obj]` | Встроенная типизированная форма для вложенного `db.JSON[Obj]` с серверной валидацией подполей. |
| `fields.MoneyMinor` | Сумма в минорных единицах (`int64` на проводе) со статической `fields.Currency("RUB")` или динамической `fields.CurrencyColumn("currency")`. |
| `fields.ScaledInt`, `fields.Bytes`, `fields.DurationMs` | Целочисленный ввод с фиксированной десятичной точностью и форматтеры байтов/миллисекунд. |

```go
productFields := []flint.Field{
    fields.Color("accent", "Акцентный цвет", fields.Editable()),
    fields.KeyValue("specs", "Характеристики", fields.Editable(), fields.MaxPairs(25)),
    fields.Markdown("description", "Описание", fields.Editable()),
    fields.Code("snippet", "HTML-вставка", fields.Editable(), fields.CodeLanguage("html")),
    fields.Tags("tags", "Теги", fields.Editable(), fields.TagSuggestions("новинка", "хит")),
    fields.Password("webhook_secret", "Секрет вебхука", fields.Editable()),
    fields.MoneyMinor("price_minor", "Цена", fields.Currency("RUB"), fields.Editable()),
    fields.Integer("size_bytes", "Размер", fields.Bytes()),
    fields.Integer("duration_ms", "Длительность", fields.DurationMs()),
}
```

## Условия `When` и мульти-фильтры `WhereIn`

Условия видимости полей и секций `resource.When` поддерживают операторы
сравнения и проверки списков: `Equal`, `NotEqual`, `In`, `NotIn`, `Empty` и
`NotEmpty`. Сервер проверяет те же условия при сохранении, чтобы скрытые поля
нельзя было подменить напрямую.

Для фильтрации списка сразу по нескольким значениям (SQL `WHERE col IN (...)`)
используйте `fields.FilterMultiSelect()` на поле или конструктор `crud.In`:

```go
filters := []crud.Filter[Order]{
    crud.In("status", "Статус", orderStatuses,
        func(q *model.Builder[Order], vals []string) *model.Builder[Order] {
            return q.WhereIn("status", vals)
        },
    ),
}
```

## Файлы, галереи и RichText

- **Обычные загрузки и превью:** `fields.File` и `fields.FileFromProfile`
  хранят загруженные файлы на выбранном диске Laravel Go, а общие лимиты
  размеров и MIME-типов выносятся в именованные профили `Config.UploadProfiles`.
  Для отображения уже готовых URL изображений используются `fields.Image` и
  `fields.Avatar`.
- **Медиа-галерея:** `fields.Gallery` отображает фото и видео-файлы с
  переупорядочиванием и предпросмотром.
- **Возобновляемые загрузки (TUS):** для крупных видео и файлов подключите
  опциональный модуль `github.com/gratiflow/flint-go/integrations/gouploads` (и
  при необходимости `integrations/mediaresizer`). Загрузка переиспользует уже
  объявленное поле и политику строки без отдельных списков разрешения.
- **Общий редактор `fields.RichText`:** сохраняет валидированные узлы документа
  (никогда не исполняемый HTML/скрипты) и привязывает загруженные вложения по
  авторизованным идентификаторам отдельно от тела текста.

## Локализация через `lang/*.json` (Laravel Go `v0.5.0+`)

Флаги `fields.CreateOnly()` и `fields.UpdateOnly()` ограничивают видимость и
редактирование поля только операцией создания или обновления (проверка
выполняется на сервере fail-closed). Встраиваемые Go-структуры с тегом
`db:",embed"` мапятся по именам `<prefix>_<column>`.

Добавьте `flint.Locale` один раз и выполните миграции приложения для хранения
выбора сотрудника. Тем же модулем можно настроить текст входа, приглашения
и отказа в доступе. Сохраните параметры шаблона, например `{provider}`.

```go
flint.Locale(flint.LocaleOptions{
    Default: "ru",
    Messages: map[string]map[string]string{
        "ru": {
            "Sign in to your account": "Войти в кабинет",
            "Set password":            "Придумайте пароль",
            "Access denied.":          "Доступ ограничен.",
        },
    },
})
```

Для ресурса, поля, варианта фильтра, вкладки, раздела, пункта меню или виджета
Flint сначала проверяет собственные `Labels` или `Titles` элемента, затем
`LocaleOptions.Messages`. В каждом источнике ищется точный тег, затем базовый
язык. Поэтому `Labels["ru"]` конкретного поля важнее общего
`Messages["ru-KZ"]["Status"]`. Непустая подпись останавливает поиск, даже
если она совпадает с исходной строкой.

Затем Flint ищет в каталоге Laravel Go структурный ключ, если он предусмотрен
(например, `flint.resources.orders.fields.status`), и английскую строку.
Laravel учитывает свой запасной язык. Для штатных элементов остаётся
встроенный перевод Flint, для остальных — исходный текст приложения.

Гостю передаются только строки его экрана. Пользователь панели получает
настроенные сообщения своего языка, поэтому хранить в них секреты нельзя.
Для собственных компонентов используйте [SDK](sdk.md), для переводимых значений
модели — [`fields.Translatable()`](../fields-and-files.md).
