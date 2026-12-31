export const english = {
  dictate: 'Dictate {label}',
  language: 'Language',
  choose: 'Choose a language',
  checking: 'Checking the speech model…',
  missing: 'Download the speech model ({size} MB) to dictate on this device.',
  install: 'Install',
  installing: 'Installing the speech model ({percent}%)…',
  ready: 'Ready to record.',
  start: 'Start recording',
  requesting: 'Requesting microphone access…',
  recording: 'Recording…',
  stop: 'Stop',
  stopping: 'Finishing the transcript…',
  preview: 'Check the transcript before inserting it.',
  transcript: 'Transcript',
  insert: 'Insert',
  cancel: 'Cancel',
  retry: 'Retry',
  limit: 'Shorten the transcript to fit the field.',
  empty: 'Enter some text before inserting.',
  unsupported: 'On-device speech recognition is unavailable.',
  unavailable: 'This browser cannot record audio.',
  denied: 'Microphone access was denied.',
  quota: 'Free up storage on this device and try again.',
  failedInstall: 'Could not install the speech model. Check your connection and storage.',
  failedLoad: 'Could not load speech recognition.',
  failedCapture: 'Could not record or recognize speech. Try again.',
}

export type Message = keyof typeof english

const russian: Record<Message, string> = {
  dictate: 'Диктовать в поле «{label}»',
  language: 'Язык',
  choose: 'Выберите язык',
  checking: 'Проверяем модель распознавания…',
  missing: 'Скачайте модель распознавания ({size} МБ) для диктовки на этом устройстве.',
  install: 'Установить',
  installing: 'Устанавливаем модель распознавания ({percent}%)…',
  ready: 'Можно начать запись.',
  start: 'Начать запись',
  requesting: 'Запрашиваем доступ к микрофону…',
  recording: 'Идёт запись…',
  stop: 'Остановить',
  stopping: 'Завершаем распознавание…',
  preview: 'Проверьте текст перед вставкой.',
  transcript: 'Распознанный текст',
  insert: 'Вставить',
  cancel: 'Отмена',
  retry: 'Повторить',
  limit: 'Сократите текст, чтобы он поместился в поле.',
  empty: 'Введите текст для вставки.',
  unsupported: 'Распознавание речи на устройстве недоступно.',
  unavailable: 'В этом браузере недоступна запись звука.',
  denied: 'Доступ к микрофону запрещён.',
  quota: 'Освободите место на устройстве и повторите попытку.',
  failedInstall: 'Не удалось установить модель. Проверьте подключение и свободное место.',
  failedLoad: 'Не удалось загрузить распознавание речи.',
  failedCapture: 'Не удалось записать или распознать речь. Повторите попытку.',
}

function catalog(messages: Record<Message, string>) {
  return Object.fromEntries(Object.entries(messages).map(([key, text]) => ['dictation.' + key, text]))
}

export const messages = { en: catalog(english), ru: catalog(russian) }
