# Установлення Magento-пакетів

Magento-пакети додають магазину інструментацію: 
- базовий модуль — браузерний збір (RUM), CPU-профілі та метрики cron; 
- серверний адаптер — траси запитів, SQL/Redis, метрики REST/GraphQL. Встановлюються через Composer у checkout магазину, версія фіксується в `composer.lock`.

## Frontend RUM та PHP CPU

У центральному майстрі відкрийте параметри проєкту. У **Що збирати?** оберіть **Повний** або увімкніть **Frontend RUM** і **PHP CPU-профілі** окремо. У YAML це `features: [otel, rum, profiles]`. Збережіть потрібні вам метрики служб та інші функції у списку.

Створіть і передайте новий комплект. На native-сервері запустіть `observability setup --prepare` з нового `agent/` та виконайте надруковані команди Composer. Для нових Magento-модулів оберіть завершення зі збіркою або активуйте їх під час штатного deployment магазину. 
Варіант `--finish --skip-magento` підходить, коли модуль уже активний і RUM увімкнено.

Після активації `Perspective_Observability` налаштування RUM доступні в **Stores → Configuration → Advanced → Observability**. Для окремого deployment увімкніть їх через `bin/magento config:set observability/browser/enabled 1`. Згоду на збір передає CMP магазину. PHP CPU потребує Excimer у робочому FPM та запущеного Profile gateway. [Перевірки магазину](../project-checks.md)

## Вибір адаптера за версією PHP

| PHP | Адаптер | Magento-модуль | Вимоги |
| --- | --- | --- | --- |
| 8.1–8.5 | Otel (нативний, fork 3.x) | `Perspective_ObservabilityOtel` | `ext-opentelemetry ^1.4`, `protobuf` |
| 7.4–8.0 | Compat (плагінний) | `Perspective_ObservabilityCompat` | `ext-curl` |

Обидва адаптери вибираються однією Composer-залежністю: `perspective/module-observability-otel` має лінійку 1.x (метапакет, тягне Compat, PHP 7.4–8.0) і лінійку 3.x (нативний fork на ext-opentelemetry, PHP 8.1+). Composer обирає лінійку за фактичним PHP. Для CPU-профілів в обох варіантах потрібен `excimer`. Без серверного трасування адаптер не потрібен — вистачить базового модуля.

Нативний fork дає повне покриття: HTTP, SQL з текстом запитів, Redis, кеш, EAV/repository, бізнес-шар (pricing/cart/shipping), events, CLI/indexer. Compat — базове трасування HTTP, SQL (тільки тривалість), шаблонів, cron і черг через Magento-плагіни; пряму інструментацію поза адаптерами Magento не виконує, траси надсилає в Zipkin-форматі на локальний Collector (порт 9411).

## Передумови

Виконуйте під PHP застосунку (для контейнерів — у контейнері збірки). Для нативного Otel розширення мають бути встановлені й увімкнені **до** `composer require`:

```bash
php --ri opentelemetry   # Otel, PHP 8.1+
php --ri curl            # Compat, PHP 7.4-8.0
```

Команди встановлення PHP-розширень — у файлі `php-environment.md` комплекту агентів. `composer check-platform-reqs` перевіряє фактичний runtime; не обходьте залежності через `--ignore-platform-reqs`.

## Установлення

Із кореня Magento:

```bash
composer config repositories.perspective-observability git https://github.com/perspectiveteamcom/magento2-observability.git
composer config repositories.perspective-observability-otel git https://github.com/perspectiveteamcom/magento2-observability-otel.git
composer config repositories.perspective-observability-compat git https://github.com/perspectiveteamcom/magento2-observability-compat.git
```

Базовий модуль і серверний адаптер (Composer сам обере Otel чи Compat за версією PHP):

```bash
composer config allow-plugins.cweagans/composer-patches true
OTEL_PHP_AUTOLOAD_ENABLED=false composer require 'perspective/module-observability:^1.0' 'perspective/module-observability-otel:^1.0 || ^3.0' --with-dependencies
composer check-platform-reqs
```

Для native-майстра пакет встановлюється за точною ревізією з `agent/otel-fork.json` (лінійка 3.x): майстер друкує готову команду. Установлення `^1.0 || ^3.0` призначене для ручного шляху й оточень без майстра.

Тільки базовий модуль (без серверного трасування):

```bash
OTEL_PHP_AUTOLOAD_ENABLED=false composer require 'perspective/module-observability:^1.0' --with-dependencies
```

## Увімкнення

```bash
# PHP 8.1+ (Otel)
php bin/magento module:enable Perspective_Observability Perspective_ObservabilityOtel

# PHP 7.4-8.0 (Compat)
php bin/magento module:enable Perspective_Observability Perspective_ObservabilityCompat

# тільки базовий модуль
php bin/magento module:enable Perspective_Observability
```

Далі — штатне розгортання магазину: `setup:upgrade`, DI/static-content збірка, очищення кешу. При переході між Compat і нативним Otel (наприклад, оновлення PHP з 8.2 до 8.3) вимкніть попередній серверний модуль у старій збірці, оновіть Composer-залежності й увімкніть новий після оновлення. Базовий модуль залишається.

## Після установлення

Збережіть `composer.json` і `composer.lock` у репозиторії Magento; наступні розгортання використовують звичайний `composer install`. Для серверного трасування підключіть `php.env` (файл `php-environment.md` у комплекті агентів) до FPM, cron і consumers та перезапустіть їх. `php_version` у YAML агентів має збігатися з PHP застосунку: від нього залежать вибір адаптера, формат експорту та локальні порти Collector.

Опис функцій: [базовий модуль](https://github.com/perspectiveteamcom/magento2-observability), [Otel](https://github.com/perspectiveteamcom/magento2-observability-otel), [Compat](https://github.com/perspectiveteamcom/magento2-observability-compat). Деталі трасування — в розділі «Серверне трасування Magento».
