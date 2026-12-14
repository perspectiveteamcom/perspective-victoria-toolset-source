# Алерти проєктів у Grafana

## Увімкнення

1. Згенеруйте комплект і підключіть його до Grafana через менеджер. У **Alerting → Alert rules** з’явиться папка `Alerts · <проєкт>`. Центральний HTTPS-пробник працює незалежно від агентів магазину. Для старих комплектів додайте пробник та його vmagent у Compose центру. Правило відсутності результатів повідомить про прогалину.
2. Для вже підключеного проєкту згенеруйте та підключіть свіжий комплект. Перенесіть власні правила vmalert зі старого `central/alerts.yml`, якщо вони є. Стандартні правила тепер обчислює Grafana.

## Slack

1. У Slack API створіть застосунок, увімкніть **Incoming Webhooks** і натисніть **Add New Webhook to Workspace**. Виберіть канал. Збережіть URL як секрет. [Інструкція Slack](https://api.slack.com/messaging/webhooks)
2. У **Alerting → Contact points** створіть або відкрийте **Slack**. Вставте **Webhook URL** для нової точки. У додаткових параметрах задайте обидва поля.

   - **Title** `{{ template "observability.slack.title" . }}`
   - **Text Body** `{{ template "observability.slack" . }}`

   Залиште **Disable resolved message** вимкненим. Натисніть **Test** і збережіть.
3. У **Alerting → Notification policies** створіть маршрут `managed_by = observability` до наявної точки контакту Slack. Вимкніть **Continue matching siblings**. Групуйте за `project, environment, alert_template`, щоб обидва HTTPS endpoints одного проєкту були в одному повідомленні. [Політики Grafana](https://grafana.com/docs/grafana/latest/alerting/configure-notifications/create-notification-policy/)
4. Задайте **Group wait** `30s`, **Group interval** `5m`, **Repeat interval** `5d`. Залиште повідомлення про відновлення увімкненими. Для іншої частоти можна створити дочірній маршрут за міткою `notification` до тієї ж точки контакту Slack. Перевірте інтервали на вже наявних дочірніх маршрутах.

Якщо повідомлення приходить раніше за **Repeat interval**, перевірте **Alert rules → History** та склад групи. Зміна інстансів або нове спрацювання може відправити повідомлення раніше. [Інтервали Grafana](https://grafana.com/docs/grafana/latest/alerting/fundamentals/notifications/group-alert-notifications/)

При `storefront-access` перевірте `probe_source` та `instance` або `synthetic_journey` в інстансі алерту. Код 403 означає, що конкретний запит центрального монітора відхилили. Знайдіть причину відмови у журналах CDN, WAF або origin за часом, шляхом та вихідною IP-адресою центрального сервера. На час розслідування можна створити **Silence** за точними мітками `project` і `alert_template=storefront-access`. [Silences у Grafana](https://grafana.com/docs/grafana/latest/alerting/configure-notifications/create-silence/)

Порожні **Title** і **Text Body** вмикають стандартний формат із `Value`, `Labels` та довгими URL. Якщо шаблонів ще немає у Grafana, оновіть їх на центральному сервері з каталогу репозиторію командою `./observability alerts --active --restart`.

> 🔴 ways-prod · OpenSearch is unavailable

Щоб посилання в Slack відкривали потрібну Grafana, у `/opt/victoria/.env` задайте `GRAFANA_ROOT_URL=https://grafana.example.com/`, замінивши приклад фактичною HTTPS-адресою. У `/opt/victoria` запустіть `./observability` і виберіть **1. Центр: початкове налаштування та запуск**. Менеджер застосує активний набір Compose-файлів, і Grafana отримає нові змінні середовища. Окремий `docker compose restart` використовує наявні змінні контейнера. Перевірте посилання в новому повідомленні Slack. [Налаштування Grafana](https://grafana.com/docs/grafana/latest/setup-grafana/configure-grafana/#root_url)

**Test приходить, алерт у Firing або Alerting, а Slack мовчить.** Кнопка **Test** надсилає повідомлення прямо до contact point. Перевірте, що маршрут у **Default policy** показує **Delivered to Slack** і має активний інстанс. Одержувач `empty` означає, що алерт не потрапив на маршрут Slack. Стандартні правила комплекту використовують **Default policy**. Окреме іменоване дерево, наприклад `ways.nl`, працює для правил, яким його явно призначено.

## Стандартні правила проєкту

| Ключ | Умова | Маршрут |
| --- | --- | --- |
| `mysql`, `search`, `redis`, `varnish`, `fpm` | Свіжі дані перевірки показують недоступність служби протягом 30 с. Збій самого scrape обробляє `scrape` | incident |
| `storefront` | ≥75% HTTPS перевірок не пройшли за 2 хв на конкретному URL, є ≥75% запланованих результатів. 401/403/429 обробляє окреме правило. Підтвердження відновлення займає 1 хв | incident |
| `storefront-access` | ≥80% запитів пробника до URL відхилено за 10 хв і є ≥75% результатів. Для браузера потрібні щонайменше два окремі відхилені запуски | monitoring |
| `storefront-probe` | Менше 75% запланованих результатів за 2 хв для налаштованого HTTPS пробника | monitoring |
| `errors` | Згладжена частка помилок за добу >3× медіани за відповідний день минулого тижня та два сусідні дні | owner |
| `latency` | Призупинено за замовчуванням. У разі ввімкнення правило спрацьовує, коли p95 маршруту за останні 24 год >1,5× середнього добового p95 за відповідні вікна 7, 14 і 21 день тому. Перевищення має тривати 2 год. Сповіщення про відновлення надходить після 4 год без перевищення | owner |
| `http5xx` | Старе правило залишається призупиненим за замовчуванням | incident |
| `slo-burn` | Частка 5xx >14,4× бюджету, заданого як 1 − SLO, за 1 год і 5 хв. Для малих вибірок перевіряє 30 хв замість 5 хв | incident |
| `bot-traffic` | Зростання трафіку відносно звичного рівня разом із часткою 403/429 або ознаками насичення FPM | owner |
| `scrape`, `agent-missing` | Більшість scrape перевірок невдалі або агент перестав надсилати свіжі дані. Нещодавно відомі вузли перевіряються окремо | monitoring |
| `profile-delay`, `profile-capacity` | Вік найстарішого профілю перевищив ціль або черга перевищила 80% ліміту за профілями чи байтами | monitoring |
| `browser-journey`, `browser-runner` | Щонайменше два окремі невдалі запуски або відсутність звіту за три інтервали для сценарію з конфігурації комплекту | incident / monitoring |
| `disk`, `memory` | Вільно <15% на доступній для запису файловій системі або доступно <10% пам’яті | owner |
| `disk-exhaustion`, `memory-pressure` | Тренд прогнозує заповнення диска за 6 год або нестачу пам’яті підтверджують PSI чи OOM | incident |
| `fpm-queue` | Черга перевищує 50% місткості протягом 5 хв | owner |
| `cron`, `cron-telemetry` | Вік відомого heartbeat >3× інтервалу за свіжих SQL спостережень. Окреме правило сигналізує про застарілий SQL збір, що раніше працював | owner / monitoring |

`errors` використовує три добові вибірки в межах стандартного 14-денного зберігання журналів. `latency` і `bot-traffic` потребують двох придатних історичних вікон. Для `latency` поточне та кожне історичне добове вікно мають містити щонайменше 20 запитів на маршрут. Перевірка виконується кожні 15 хв.

## Налаштування проєкту

Створіть `config/projects/shop-stage.alerts.yaml`:

```yaml
rules:
  storefront-access:
    enabled: false
  cron:
    enabled: true
```

Якщо геоблокування навмисно відхиляє запити центра, цей приклад призупиняє правило `Central monitor access rejected` лише для `shop-stage`. **Silence** тимчасово приховує сповіщення, а `enabled: false` зупиняє обчислення правила та прибирає його з активних алертів. Для відновлення задайте `enabled: true` або вилучіть override і повторно застосуйте provisioning цього проєкту.

- Для будь-якого правила задайте `enabled`, `severity`, `title`, `for` або `keep_firing_for`.
- Для простих порогів задайте `threshold` і `compare: gt|lt`. Для вікон, маршрутів, кодів, кількості зразків і складених порогів змініть `query` або `condition`. Для `errors` задайте `window` і зміщення `history` у секундах. `condition` порівнює поточне `$A` з історичними `$B`, `$C`, `$D`.
- Повні вирази та ключі є в `config/grafana/alerting/rules.yaml`. Для нового правила вкажіть `title`, `severity`, `for`, `query`, поріг і за потреби `requires`. Власне правило можна створити й у Grafana з Metrics/Logs datasource проєкту та мітками `managed_by=observability`, `project`, `severity`.
- Відсутні дані зберігають останній стан, якщо саме правило не перевіряє відсутність сигналу. Помилки datasource видно в Grafana. Правки до шаблонних правил застосовуються з YAML.

## Застосування до підключених проєктів

Оновіть центральний checkout до релізу з новими правилами і готовим CLI. Перевірте локальні `config/projects/*.alerts.yaml` та створіть маршрути Grafana, описані вище.

```bash
cd /opt/victoria
git pull --ff-only
# Встановіть відповідний runtime-архів за інструкцією setup-репозиторію.
./observability alerts --active --restart
```

Команда `alerts --active` читає активний список центрального Compose та оновлює правила всіх комплектів у ньому. `--restart` один раз перезапускає Grafana після запису provisioning. Для поетапної перевірки спочатку запустіть `./observability alerts --bundle projects/shop-stage`. Додайте `--install` для встановлення одного проєкту, після чого перезавантажте provisioning через Grafana Admin API або перезапустіть Grafana.

У **Alerting → Alert rules** перевірте папки активних проєктів у розділі **Grafana-managed**, стан `http5xx` та маршрути для 403 і відсутніх результатів. Оновлення вимикає **Manage alerts via Alerting UI** для проєктних Metrics та Service health datasource. Grafana далі використовує їх для запитів у правилах, панелях та Explore.

Для `cron` у Grafana Explore перевірте `magento_cron_sql_heartbeat_seconds` і `magento_cron_sql_observed_seconds`. Якщо heartbeat ніколи не надходив, увімкніть підтримку Magento heartbeat та SQL collector на потрібному хості. Правила браузера використовують `central/synthetic.json` зі встановленого комплекту. Поточні шлюзи профілів використовують відомі ліміти, а новий шлюз експортує власні ліміти через метрики.

Для порогів, заданих ціллю, додайте `objective` в окремий проєктний override. `slo-burn` приймає частку цільової доступності, наприклад `0.999`. `cron`, `profile-delay` і `disk-exhaustion` приймають відповідний інтервал у секундах. Перевизначення `notification` приймає `incident`, `monitoring` або `owner`.

## Власні правила проєктів

Правила з `projects/<bundle>/central/alerts.yml` обчислює спільний `project-vmalert`. Майстер підключає їх під час активації комплекту й обмежує запити його обліковим записом VictoriaMetrics. Для ручного застосування перегляньте [перевірку та оновлення правил](../../common/customization.md#алерти-та-recording-rules). Маршрути цих сповіщень задає Alertmanager.

## Правила самого центру

`config/central-alerts.yml` виконує vmalert. `CentralTargetDown` перевіряє `up` (2 хв), `CentralDiskSpaceLow` — <15% вільного місця (5 хв), `CentralMemoryPressure` — <10% доступної пам’яті (5 хв). Змінюйте `expr`, `for` та `severity` у цьому файлі. Одержувач для цих правил задається в `config/alertmanager.yml`. Щоб перечитати центральні правила після оновлення файлу, виконайте `docker compose -f compose.central.yaml restart vmalert` у центральному checkout.
