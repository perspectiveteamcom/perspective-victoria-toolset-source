# Розширення конфігурації

Зміни одного магазину зберігайте в його комплекті або репозиторії розгортання. Спільні шаблони змінюйте, коли нове налаштування потрібне всім проєктам. Генератор створює новий каталог і не оновлює вже встановлені комплекти.

| Налаштування | Де змінювати |
| --- | --- |
| Склад комплекту, адреси, вузол | YAML проєкту перед генерацією |
| Збір метрик служб | Проєктний `scrape_config`; після встановлення `scrape.yml` агента |
| Журнали, OTLP, маскування полів | `collector.yaml` агента |
| Вибірка трас і профілі | `php.env` для FPM, cron та обробників черг |
| Алерти проєкту | [Правила Grafana та Slack](project-alerts.md) |
| Одержувачі сповіщень | Центральний `config/alertmanager.yml` |
| Панелі Grafana | Встановлений JSON у `config/grafana-central/dashboards/` |
| Поведінка конкретного магазину | Власний Magento-модуль через [точки розширення](https://github.com/perspectiveteamcom/magento2-observability/blob/main/README.md#точки-розширення) |

## Де лежать конфігурації після встановлення

### Сервер проєкту (native)

| Шлях | Вміст |
| --- | --- |
| `/opt/observability/<slug>/` (`agent_root`) | `collector.yaml`, `scrape.yml`, `agent.env`, `php.env`, `write-token`, `deployment.json`, `run-with-telemetry`, `exporters/` |
| `/var/lib/observability-<slug>/` (`state_root`) | Дискові черги Collector (`collector/`), vmagent (`metrics/`), SQLite-черга профілів (`profiles/`) |
| `/usr/local/bin/` | `otelcol-contrib`, `vmagent-prod` та експортери |
| `/etc/systemd/system/observability-<slug>-*.service` | Юніти агентів та обраних експортерів |
| `/var/lib/observability-setup/<slug>/` | `settings.json` майстра, `backups/`, receipts |
| Конфігурації магазину, змінені майстром | `zz-observability-<slug>.conf` у каталозі пулів FPM, конфіг-додаток `observability-<slug>.conf` біля unit-файлів служб черг, маркеровані блоки `# observability …` у Nginx, обгортка `run-with-telemetry` у crontab |

Для Docker ті самі конфігурації лежать у каталозі агентів і монтуються в контейнери; для Kubernetes — у ConfigMap `observability-config`, черги — на PVC.

### Центральний сервер

| Шлях | Вміст |
| --- | --- |
| `<інсталяція>/compose.central.yaml` + `projects/<slug>/central/compose.yaml` | Запуск центрального стеку та проєктних служб |
| `<інсталяція>/config/` | `alertmanager.yml`, `central-alerts.yml`, `scrape-central.json`, `grafana-central/` (встановлені панелі й provisioning) |
| `<інсталяція>/secrets/` | `auth.yml` vmauth, `tenants/<project>.json` (токени) |
| `<інсталяція>/projects/<slug>/central/` | Проєктні `alerts.yml`, `synthetic.json`, `datasources.yml`, панелі |
| `<інсталяція>/.local/jaeger/` | Ресурси Jaeger UI, потрібні працюючому центру |

## Що робити після зміни конфігурації

Загальний порядок для кожної служби один і той самий: зберегти попередній файл → перевірити конфігурацію вбудованим інструментом → перезапустити **лише цю** службу → перевірити дані. Не перезапускайте весь стек або FPM магазину заради зміни одного агента.

| Змінено | Перевірка | Застосування |
| --- | --- | --- |
| `collector.yaml` | `otelcol-contrib validate --config=collector.yaml` | `systemctl restart observability-<slug>-collector` / `docker compose restart collector` |
| `scrape.yml` | `vmagent-prod -promscrape.config=scrape.yml -promscrape.config.dryRun` | `systemctl restart observability-<slug>-vmagent` / `docker compose restart vmagent` |
| `php.env` | — (значення читаються при старті процесу) | Повторне підключення оточення через проєктний майстер або ручне застосування до FPM, cron та consumers з їхнім перезапуском |
| `exporters/*.cnf`, `exporters.env` | — | Перезапуск лише відповідного exporter-юніта |
| Проєктні `alerts.yml` | `docker compose run --rm --no-deps vmalert-<slug> -rule=/etc/vmalert/alerts.yml -dryRun` | `docker compose kill -s SIGHUP vmalert-<slug>` |
| `alertmanager.yml` | `amtool check-config` (див. нижче) | `docker compose kill -s SIGHUP alertmanager` |
| `secrets/auth.yml` (токени vmauth) | — | `docker compose exec -T vmauth /bin/sh -c 'kill -HUP 1'` |
| Панелі Grafana (JSON provisioning) | Запит спершу в Explore | Підхоплюється автоматично за інтервалом provisioning |
| `synthetic.json` / `synthetic-auth.env` | — | `docker compose up -d --no-deps synthetic-<slug>` (зміна `env_file` потребує `up`, не `restart`) |

Нюанси:

- Редагування файлу на диску не змінює вже запущений процес: FPM, cron і consumers читають `php.env` лише при старті.
- Синтетичні перевірки очікують HTTP 200 і видимі елементи сторінки; поля `synthetic.failure.reason`, `http.response.status_code` та `url.full` показують причину і адресу без query string.
- Якщо редактор замінив файл через перейменування, одиночний Docker bind mount може залишитися на старому файлі — перезапустіть відповідний контейнер.
- Після зміни конфігурації Центр не потребує синхронізації: агенти самі надсилають дані за своїми конфігураціями.

Нижче `shop-stage` є прикладом назви середовища. Замініть його на свій slug. Для другого вузла цього самого середовища задайте інший `node_name` і окремий каталог комплекту; доступи до сховища залишаються спільними.

## Метрики служб

Поруч із YAML проєкту створіть `scrape-extra.yaml` зі списком завдань Prometheus. Приклад для служб у Docker-мережі магазину:

```yaml
- job_name: redis
  static_configs:
    - targets: [redis-exporter:9121]
- job_name: mysql
  static_configs:
    - targets: [mysql-exporter:9104]
- job_name: rabbitmq
  static_configs:
    - targets: [rabbitmq:15692]
```

У YAML проєкту додайте:

```yaml
scrape_config: scrape-extra.yaml
features: [infrastructure]
```

Збережіть інші потрібні `features`. Шляхи `scrape_config`, `binaries` та `output` у YAML відраховуються від самого YAML-файла; однойменні параметри командного рядка від поточного каталогу.

`targets` мають бути доступні саме vmagent. Для native це часто `127.0.0.1:<порт>`; для Docker це ім'я служби в спільній мережі; для Kubernetes це Service DNS. Метрики RabbitMQ потребують увімкненого `rabbitmq_prometheus`; генератор не змінює брокер. Аналогічно FPM потребує status endpoint, а БД окремого користувача для моніторингу.

У Docker задайте адреси експортерів у `.env`: `REDIS_ADDR`, `MYSQL_ADDRESS`, `PHP_FPM_SCRAPE_URI`, `OPENSEARCH_URI`. Для MySQL заповніть `mysql-exporter.cnf` за форматом mysqld-exporter. Після цього запустіть потрібні профілі з каталогу агентів:

```bash
docker compose --profile infrastructure --profile mysql up -d
```

Для native приклади експортерів містяться в `exporters/`; встановіть лише потрібні служби. Для Kubernetes експортери розгортає команда кластера. Саме значення `infrastructure` не створює облікових записів і не відкриває доступів.

У згенерованому `scrape.yml` уже є завдання агентів та мітки `project`, `environment`, `agent_node`. Додайте свої завдання, зберігши їх. Перевірте конфігурацію перед застосуванням:

```bash
# Native
vmagent-prod -promscrape.config=scrape.yml -promscrape.config.dryRun

# Docker, із каталогу агентів
docker compose run --rm --no-deps vmagent \
  -promscrape.config=/etc/vmagent/scrape.yml -promscrape.config.dryRun
```

Після перенесення перевіреної конфігурації перезапустіть лише vmagent: `systemctl restart observability-shop-stage-vmagent` або `docker compose restart vmagent`. У Grafana перевірте свіжі `up{job="redis"}` і `redis_up`: перша метрика показує доступність експортера, друга доступність Redis.

## Журнали та Collector

Щоб читати додатковий журнал, додайте його до `receivers.filelog/magento.include` у `collector.yaml`. Шлях задають у файловій системі Collector. У контейнері також потрібне монтування цього файла або каталогу лише для читання. Перевірте формат багаторядкових записів і права після ротації.

Оператори `filelog/magento.operators` розбирають рядки Monolog `[час] channel.РІВЕНЬ: повідомлення`: вони заповнюють `_time` подією, `severity_number`/`severity_text` (рівень у VMUI) і залишають у `_msg` лише текст повідомлення без префікса з часом. Нестандартні рядки проходять як є (`on_error: send_quiet`), тому для журналу з іншим форматом оператори не заважають.

Для нового receiver додайте його до відповідного `service.pipelines`. Визначення receiver поза pipeline не запускає збір. Зберігайте `memory_limiter`, проєктні мітки, `transform/privacy`, обмеження черги та обробку delta-метрик. Якщо передаєте і Monolog OTLP, і ті самі файли, записи можуть дублюватися.

Змінюйте маскування в `transform/privacy` й перевіряйте фактичний запис у сховищі. Email, токени, текст SQL, повний URL, тіло запиту та ідентифікатори покупців не повинні потрапляти в мітки метрик. Для власних метрик використовуйте обмежені значення на кшталт `result=success|error`; зростання кількості унікальних міток збільшує витрати пам'яті та диска.

```bash
# Native, із підготовленим оточенням агента
otelcol-contrib validate --config=collector.yaml

# Docker, із каталогу агентів
docker compose run --rm --no-deps collector validate --config=/etc/otel/config.yaml
```

Після перевірки перезапустіть лише Collector. Для Kubernetes оновіть ConfigMap і виконайте `kubectl -n shop-stage rollout restart statefulset/observability`, потім `rollout status`. Черги залишаються на PVC. Доставку перевіряйте за [інструкцією перевірки](project-checks.md).

## Браузерні синтетичні перевірки

Сценарії працюють на центральному сервері. У `projects/<project>/central/synthetic.json` задайте фактичний `origin` магазину та його маршрути й селектори. Перевірка очікує HTTP 200 і видимі елементи сторінки. HTTP 401/403 означає відмову доступу до сторінки; це не помилка доставки журналів. Поля `synthetic.failure.reason`, `http.response.status_code` та `url.full` показують причину і адресу без query string.

Для stage із Basic Auth створіть поруч файл `synthetic-auth.env` із правами `0600`:

```dotenv
SYNTHETIC_HTTP_USERNAME='monitoring'
SYNTHETIC_HTTP_PASSWORD='пароль облікового запису для перевірок'
```

Комплекти підключають цей необов'язковий файл через `env_file` у службі `synthetic-<project>` центрального Compose-файлу:

```yaml
env_file:
  - path: ./projects/shop-stage/central/synthetic-auth.env
    required: false
```

Шлях у прикладі відносний до `/opt/victoria`, де лежить головний Compose-файл. Підставте назву свого середовища. Пароль не записуйте в `synthetic.json`: цей файл доступний для читання процесу браузера й використовується у проєктних комплектах. Credentials із `synthetic-auth.env` передаються тільки центральному браузеру та обмежені `origin` перевірки.

Застосуйте зміни з `/opt/victoria`, використовуючи повний збережений список `COMPOSE_FILE` або всі потрібні `-f`:

```bash
docker compose up -d --no-deps --build synthetic-shop-stage
docker compose logs --since 2m synthetic-shop-stage
```

Зміна `env_file` потребує `up`, а не лише `restart`. У журналі очікується `success: true` для кожного сценарію. Синтетичний браузер встановлює DNT і не створює RUM-вимірювань: він перевіряє сторінки, а FCP/INP та браузерні помилки надходять від реальних вибраних sampling відвідувань зі згодою. [Налаштування HTTP authentication у Playwright](https://playwright.dev/docs/network#http-authentication).

## Алерти та recording rules

Стандартні [алерти проєкту](project-alerts.md) обчислює Grafana. Власні правила з `central/alerts.yml` обчислює `vmalert-<slug>`. Він читає тільки відповідний обліковий запис сховища. Додайте групу до `groups` у `projects/shop-stage/central/alerts.yml`:

```yaml
- name: project-queues
  rules:
    - record: project:rabbitmq_messages_ready:sum
      expr: sum(rabbitmq_queue_messages_ready)
      labels: {project: shop-stage, environment: stage}
    - alert: ProjectQueueBacklog
      expr: sum(rabbitmq_queue_messages_ready) > 1000
      for: 10m
      labels: {severity: warning, project: shop-stage, environment: stage}
      annotations:
        summary: 'У чергах понад 1000 повідомлень протягом 10 хвилин'
```

Це приклад порога. Перед його застосуванням перевірте назву метрики в Explore та звичайну довжину черг свого магазину. Відсутність метрики відрізняється від нуля; для контролю відсутніх даних додайте окреме правило лише для обов'язкового джерела. Генератор не додає `MagentoCronMissing` у комплект без `otel`.

У `/opt/victoria` задайте `COMPOSE_FILE` з головним і всіма встановленими проєктними Compose-файлами або передавайте їх через `-f`. Перевірте й перечитайте правила:

```bash
docker compose run --rm --no-deps vmalert-shop-stage \
  -rule=/etc/vmalert/alerts.yml -dryRun
docker compose kill -s SIGHUP vmalert-shop-stage
docker compose logs --since 2m vmalert-shop-stage
```

Перевірка синтаксису не підтверджує правильність порога. Виконайте вираз у Grafana, перевірте стан правила та доставку тестового сповіщення у своєму тестовому середовищі. `config/central-alerts.yml` контролює сам центр; проєктні правила туди не додають.

Якщо редактор або процес розгортання замінив файл через перейменування, одиночний Docker bind mount може залишитися на старому файлі. У такому разі перезапустіть відповідний контейнер і повторно перевірте завантажені правила.

## Маршрути сповіщень

Типовий `local-only` у `config/alertmanager.yml` записує сповіщення в локальний приймач. Для робочої доставки створіть receiver з потрібним каналом і додайте маршрут за міткою проєкту:

```yaml
# Додайте елемент до route.routes, зберігши інші маршрути.
- matchers: ['project="shop-stage"']
  receiver: shop-team
```

`shop-team` має існувати в `receivers`. Доступи каналу зберігайте як секрети установлення. Перевірте конфігурацію й перечитайте її без перезапуску стеку:

```bash
docker compose run --rm --no-deps --entrypoint /bin/amtool alertmanager \
  check-config /etc/alertmanager/config.yml
docker compose kill -s SIGHUP alertmanager
```

## Панелі та власні операції

Панелі з файлового provisioning змінюйте через їхній JSON у центрі (`config/grafana-central/dashboards/`). Зберігайте UID панелі та посилання на джерело даних свого проєкту. Спочатку перевірте запит у Explore; Grafana підхоплює зміну файла за інтервалом provisioning.

Власні spans і метрики бізнес-операцій додавайте в окремому модулі магазину за інструкцією обраного адаптера: [Otel](https://github.com/perspectiveteamcom/magento2-observability-otel/blob/main/README.md#точки-розширення) або [Compat](https://github.com/perspectiveteamcom/magento2-observability-compat/blob/main/README.md#розширення-й-обмеження). Помилка збору має залишати незмінними результат і виняток бізнес-операції. У спільному модулі залишаються тільки стандартні точки Magento; для нового магазину достатньо його конфігурації та окремих розширень.
