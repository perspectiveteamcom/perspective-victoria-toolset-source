# Серверне трасування Magento

Центр зберігає й показує те, що надіслав PHP. Налаштування Grafana, Jaeger чи MySQL exporter не додають SQL/Redis spans до запиту. Опис нижче стосується нативного `perspective/module-observability-otel` лінійки **3.x** (fork) на PHP 8.1–8.5. Compat (PHP 7.4–8.0) має вужче покриття: HTTP, SQL без тексту запитів, шаблони, cron і черги через Magento-плагіни; без Redis, кешу, EAV та бізнес-шару.

## Що означає повнота траси

Jaeger показує spans, створені інструментацією. Він не перехоплює кожен PHP-метод. Поточний модуль не створює окремий span для кожного repository, model, plugin, block або виклику ObjectManager. Робота цих методів входить у час найближчого інструментованого батька, наприклад template чи HTTP request. Велика ширина template span не означає, що цей час витрачено тільки на PHP-код самого шаблону.

Оновлення UI може покращити пошук і відображення вже записаних операцій. Додати відсутні SQL/Redis або бізнес-операції може лише інструментація на сервері проєкту. Вимкнення event/template spans зменшує шум, але саме по собі не розширює покриття. Параметри `OBSERVABILITY_TRACE_*` потребують Otel 2.1.0+; у старіших релізах нових hooks і керування деталізацією немає.

`OTEL_TRACES_SAMPLER_ARG=1` збільшує кількість записаних трас, але не додає нових типів spans усередині запиту. Не використовуйте цей параметр як виправлення відсутніх PHP-методів.

Для пошуку витрат CPU у звичайних PHP-методах відкрийте **Overview → Explore PHP CPU profiles**: це окремий канал Excimer/Pyroscope. Він показує вибірки стеків, а не точну кількість усіх викликів і не час очікування SQL/мережі. Для потрібних бізнес-методів із точним часом і кількістю викликів додайте цільові OTel hooks або spans у проєктному модулі.

## Відомі межі поточної інтеграції

Поточна інтеграція вже використовує upstream `open-telemetry/opentelemetry-auto-magento2`, `auto-pdo` та `auto-curl`. Додатковий модуль змінює експортування й деталізацію; це не готовий повний APM-агент. HTTP root upstream Magento починається на `Http::launch()`. Виклики PDO поза активним request/job span можуть утворювати самостійні траси. Фільтр `span.kind=server` у Jaeger лише приховує їх у пошуку, але не виправляє контекст і не відновлює відсутні PHP spans. Окремі trace ID не можна надійно об’єднати за близьким часом.

## Що записується

| Джерело | Дані | Межі |
| --- | --- | --- |
| HTTP Magento | Маршрут, статус, тривалість, батьківська траса | Відповідь із Varnish без PHP не створює PHP-трасу |
| PDO / MySQL | prepare, execute, query, fetchAll, транзакції; нормалізований SQL, операція й перша знайдена таблиця | prepare/fetch не є окремими SQL-запитами до сервера; для кількості виконань рахуйте execute/query/exec |
| Redis | Команда, час, тип помилки; Credis, phpredis/RedisCluster, Predis | Ключі, значення, паролі й Lua-код не записуються. Pipeline-команди вимірюють відповідний PHP-виклик, а не окремий мережевий round trip |
| cURL | Вихідні HTTP-виклики через встановлену OTel-інструментацію | Власні socket-клієнти потребують окремих hooks |
| Cron / черги | Виконання відомих Magento jobs і обробників | Власні entry points потрібно інструментувати окремо |

У нових комплектах `php.env` event dispatch, observers і templates увімкнено. Вимикати їх варто лише свідомо для зменшення деталізації: значення `false` прибирає ці Magento spans і може залишити дерево переважно з PDO/Redis. Зміна типових значень у репозиторії не змінює оточення вже запущеного FPM. Generated Proxy/Interceptor не створюють дублікати detail spans; корисна робота лишається під поточним request/cron span. Redis поза активною трасою не створює самотні root spans.

## SQL без значень

OTLP exporter модуля видаляє `db.statement` і `db.query.text` перед відправленням. Замість них додає:

- `db.query.normalized`: SQL зі значеннями та bind placeholders, заміненими на `?`, без коментарів;
- `db.operation.name`: SELECT, UPDATE тощо;
- `db.collection.name`: перша розпізнана таблиця, якщо її вдалося визначити;
- `db.query.summary`: коротка назва операції й таблиці, також додана до назви PDO span.

Приклад: `SELECT * FROM catalog_product_entity WHERE entity_id = ?`. Bind values не записуються. Запити понад 64 KiB, невідоме quoting, незавершені рядки та службові команди на кшталт SET PASSWORD не отримують нормалізованого тексту. Таблиця для складних CTE/subquery є підказкою, а не повним SQL-планом. Нормалізований текст обмежений 4096 символами.

Collector і далі видаляє сирі SQL-поля. Він зберігає нові очищені поля, тому для цієї зміни не потрібно послаблювати privacy processor або перевстановлювати агентів. Старі query text відновити неможливо.

## Параметри

Змініть значення в `<agent_root>/php.env` та повторіть підключення оточення через проєктний майстер, щоб він оновив FPM pool/cron/consumers і перезапустив обрані процеси. Саме редагування php.env не змінює вже запущений FPM. Для ручного deployment використовуйте файл `php-environment.md` із комплекту агентів.

| Змінна | Типове значення | Дія |
| --- | --- | --- |
| `OBSERVABILITY_TRACE_EVENTS` | `true` | Додає event dispatch і observers |
| `OBSERVABILITY_TRACE_TEMPLATES` | `true` | Додає виклики template fetchView |
| `OBSERVABILITY_TRACE_REDIS` | `true` | Вмикає підтримувані Redis-клієнти |
| `OBSERVABILITY_SQL_DETAILS` | `true` | Додає очищений SQL; false залишає лише наявні часові spans |
| `OTEL_PHP_INSTRUMENTATION_PDO_DISTRIBUTE_STATEMENT_TO_LINKED_SPANS` | `true` | Додає SQL shape до execute/fetch, а не тільки prepare |

Модуль задає останнє значення, лише якщо його немає в оточенні. Sampling залишається на рівні цілої траси: `OTEL_TRACES_SAMPLER=parentbased_traceidratio`, типово 10%. Кількість викликів у відкритій трасі точна для записаної траси, але не описує всі запити магазину.

## Оновлення модуля трасування

Виконайте у **новій збірці** Magento, від користувача магазину:

```bash
OTEL_PHP_AUTOLOAD_ENABLED=false composer require 'perspective/module-observability-otel:^2.1' --with-dependencies
OTEL_PHP_AUTOLOAD_ENABLED=false composer patches-relock
OTEL_PHP_AUTOLOAD_ENABLED=false composer reinstall open-telemetry/opentelemetry-auto-magento2 --prefer-dist
OTEL_PHP_AUTOLOAD_ENABLED=false php8.3 vendor/perspective/module-observability-otel/verify-patch.php
composer check-platform-reqs
```

Патч поєднує попереднє REST-виправлення з керуванням деталізацією. Збережіть composer.json, composer.lock і patches.lock.json. Перевірка патча має пройти **до** переключення робочої збірки. Виконайте штатне розгортання проєкту й перезапустіть його PHP-FPM та довготривалі consumers, щоб вони завантажили новий код. Ім’я FPM-служби беріть із параметрів проєкту.

PHP/Composer виконуйте PHP застосунку: для контейнерів — усередині контейнера, для native — відповідним PHP-бінарником. Не запускайте Composer від root і не редагуйте vendor працюючого релізу вручну.

## Приймання

Відкрийте сторінку, що доходить до PHP, та знайдіть новий `GET catalog_product_view`. У **Trace Flamegraph** пошук `PDO` має дати call counts; у span **Tags/Attributes** з’явиться `db.query.normalized`. Пошук `Redis` має показувати команди, які реально виконувалися в цій sampled трасі. Відсутність Redis у конкретному запиті сама по собі не доводить несправність.

Перевірте REST 200/401/404/500, cron та черги. Старі траси не зміняться після розгортання. Інструкція роботи з графіками — в розділі «Jaeger UI: перехід із Grafana».
