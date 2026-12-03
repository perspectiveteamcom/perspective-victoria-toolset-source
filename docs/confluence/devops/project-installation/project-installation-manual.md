# Ручне встановлення

Підготуйте й підключіть комплект у [центрі](../central-instance/central-installation.md). На сервері магазину використайте ручні кроки нижче, якщо встановлюєте агентів без `observability-agent setup`.

Один раз задайте змінні — далі команди копіюються як є:

```bash
PROJECT=shop-stage                      # slug проєкту (як у комплекті)
AGENT=/opt/observability/$PROJECT
MAGE=/srv/shop/current                  # корінь Magento
PHPV=8.3                                # версія PHP магазину
CONSUMERS=""                            # служби черг Magento (bin/magento queue:consumers:start),
                                        # через пробіл; порожньо, якщо таких немає
DEPLOY=deploy                           # користувач Magento
```

Приклад центру: `https://telemetry.example.com`.

## 1. Центральний сервер

Майстер створює профіль, готує комплект і пропонує підключити його до центрального стека. Для ручної генерації збережіть параметри в `config/projects/$PROJECT.yaml` за [прикладом профілю](https://github.com/perspectiveteamcom/perspective-victoria-setup/blob/main/examples/project.yaml). Для native або Hypernode підготуйте бінарники на архітектуру магазину, якщо їх ще немає:

```bash
cd /opt/victoria
./observability package-native-binaries ".local/build/linux-amd64" --architecture amd64 --pull
```

Запишіть у профіль `binaries: ../../.local/build/linux-amd64`. Для ARM64 підставте `arm64` у команді та шляху. Для серверних exporter, що постачаються в native-комплекті, додайте `--with-exporters` під час підготовки бінарників.

Зареєструйте лише нове середовище. Підставте вільний ID облікового запису замість `42`. Для зареєстрованого середовища одразу виконайте генерацію:

```bash
./observability tenant-auth "$PROJECT" --account 42
./observability render-project "$PROJECT" --config "config/projects/$PROJECT.yaml"
```

Залиште типовий шлях `projects/$PROJECT` для нового комплекту або готуйте оновлення в майстрі, щоб він запам’ятав новий шлях. Відкрийте `./observability --project "$PROJECT"`, підключіть останній комплект і створіть архів для магазину. Майстер оновить Grafana та спільні перевірки й правила, а також запише архів і його `.sha256` в `exports/`. [Меню центрального майстра](../central-instance/shell-manager.md)

## 2. Розміщення комплекту

Передайте архів і його `.sha256` на сервер магазину через SSH або SFTP. У прикладі замініть ім’я архіву на те, яке показав майстер.

На сервері магазину:

```bash
umask 077
ARCHIVE=shop-stage-XXXXXXXX.tar.gz
sha256sum -c "$ARCHIVE.sha256" && tar -xzf "$ARCHIVE"
sudo install -d -m 0755 -o root -g root /opt/observability
sudo install -d -m 0700 -o "$(id -u)" -g "$(id -g)" $AGENT
cp -a agent/. $AGENT/
```

У `agent/deployment.json` звірте `project`, `agent_root`, `features`, `php_version` — конфіги в комплекті згенеровані під них.

## 3. Запуск агентів (native)

### 3.1. Користувач, бінарники, права

```bash
sudo useradd --system --user-group --home-dir /nonexistent --shell /usr/sbin/nologin observability
sudo install -m 0755 $AGENT/bin/otelcol-contrib $AGENT/bin/vmagent-prod /usr/local/bin/
sudo chown -R root:observability $AGENT
sudo find $AGENT -type d -exec chmod 0755 {} +
sudo find $AGENT -type f -exec chmod 0640 {} +
sudo chmod 0644 $AGENT/php.env $AGENT/php-fpm.conf $AGENT/php-extensions.ini
sudo chmod 0755 $AGENT/run-with-telemetry
sudo install -d -m 0750 -o observability -g observability /var/lib/observability-$PROJECT
for d in collector metrics profiles; do
  sudo install -d -m 0750 -o observability -g observability /var/lib/observability-$PROJECT/$d
done
```

ACL на журнали Magento (прохід `--x` застосуйте і до symlink-цілі `$MAGE`):

```bash
sudo setfacl -m u:observability:--x /srv /srv/shop $MAGE $MAGE/var
sudo setfacl -R -m u:observability:r-X $MAGE/var/log
sudo setfacl -m d:u:observability:r-X $MAGE/var/log
sudo -u observability test -r $MAGE/var/log/system.log
```

Служби:

```bash
sudo install -m 0644 $AGENT/systemd/*.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now observability-$PROJECT-collector.service observability-$PROJECT-vmagent.service
```

Для функцій `rum`/`profiles` додайте `…-rum.service` / `…-profiles.service` (виконувані файли з каталогу `gateways/`); для `infrastructure` — юніти обраних експортерів.

### 3.2. PHP-розширення

За `php-extensions.ini` комплекту: `opentelemetry` + `protobuf` для трасування, `excimer` для профілів. Версії — у `php-versions.json`/`otel-extension.json`. Ставиться через pecl/пакети ОС/збірку phpize. Перевірка:

```bash
php --ri opentelemetry && php --ri excimer
php-fpm$PHPV -i | grep -E 'opentelemetry|excimer'
```

### 3.3. ini для CLI і FPM

```bash
sudo install -m 0644 $AGENT/php-extensions.ini /etc/php/$PHPV/cli/conf.d/99-observability-$PROJECT.ini
sudo install -m 0644 $AGENT/php-extensions.ini /etc/php/$PHPV/fpm/conf.d/99-observability-$PROJECT.ini
```

### 3.4. Статус-listener FPM (метрики `fpm`)

У пул магазину (не в усі пули) додайте:

```text
pm.status_path = /fpm-status
pm.status_listen = 127.0.0.1:<вільний порт>
```

### 3.5. Оточення FPM

Потрібні обидва кроки: конфіг-додаток (directory `.service.d/`) дає змінні master-процесу FPM, а `env[...]` у файлі пулу — робочим процесам (FPM очищає їх оточення).

```bash
sudo install -d /etc/systemd/system/php$PHPV-fpm.service.d
sudo tee /etc/systemd/system/php$PHPV-fpm.service.d/observability.conf >/dev/null <<EOF
[Service]
EnvironmentFile=$AGENT/php.env
EOF
sudo install -m 0644 $AGENT/php-fpm.conf /etc/php/$PHPV/fpm/pool.d/zz-observability-$PROJECT.conf
```

У скопійованому файлі замініть заголовок `[www]` на назву фактичного пулу магазину.

```bash
sudo php-fpm$PHPV -t
sudo systemctl daemon-reload && sudo systemctl restart php$PHPV-fpm
systemctl show php$PHPV-fpm --property=EnvironmentFiles
```

### 3.6. Cron і consumers

`run-with-telemetry` читає `php.env` і запускає команду. Обгортка ставиться перед PHP у кожній Magento-команді crontab:

```cron
* * * * * $AGENT/run-with-telemetry /usr/bin/php$PHPV $MAGE/bin/magento cron:run >> $MAGE/var/log/cron.log 2>&1
```

Службам черг Magento (`$CONSUMERS`) потрібен той самий конфіг-додаток, що й FPM: systemd-служба читає з нього `php.env`, тож трасування працює і в фонових процесах:

```bash
for unit in $CONSUMERS; do
  sudo install -d /etc/systemd/system/$unit.d
  sudo install -m 0644 /etc/systemd/system/php$PHPV-fpm.service.d/observability.conf \
    /etc/systemd/system/$unit.d/observability.conf
  sudo systemctl daemon-reload && sudo systemctl restart $unit
done
```

Supervisor — префікс `command=$AGENT/run-with-telemetry …` у `[program:…]` цього магазину, потім `supervisorctl reread && supervisorctl update <група> && supervisorctl restart '<група>:*'`.

### 3.7. Nginx: RUM і status

Комплект містить `nginx-http.conf` (зона `limit_req_zone`) і `nginx-rum.conf` (location `/__observability/rum`):

```nginx
# http-контекст:
include $AGENT/nginx-http.conf;
# server vhost магазину:
include $AGENT/nginx-rum.conf;
```

```bash
sudo nginx -t && sudo nginx -s reload
```

Для метрик Nginx потрібен приватний `stub_status`:

```nginx
server {
    listen 127.0.0.1:18080;
    location /stub_status { stub_status; }
}
```

Адресу `http://127.0.0.1:18080/stub_status` задайте в `receivers/nginx/endpoint` файлу `$AGENT/collector.yaml` і перезапустіть Collector.

### 3.8. RabbitMQ (метрики, managed)

1. `rabbitmq-plugins enable rabbitmq_prometheus`.
2. В активний `.conf` брокера:

```text
prometheus.tcp.ip = 127.0.0.1
prometheus.tcp.port = 15692
```

3. Перезапустіть брокер (AMQP-клієнти перепідключаться).
4. Додайте `127.0.0.1:15692` у scrape jobs ([метрики служб](../../common/customization.md#метрики-служб)).

### 3.9. Magento

1. Composer-пакети — [інструкція встановлення](magento-installation.md).
2. `php bin/magento module:enable Perspective_Observability Perspective_ObservabilityOtel` (PHP 8.1+) або `… Perspective_ObservabilityCompat` (PHP 7.4–8.0); адаптер відповідає `php_version` комплекту.
3. Штатний deployment: `setup:upgrade`, DI/static-content збірка, кеш; у production перевірте `pub/static/deployed_version.txt`.

## 4. Перевірки перед запуском

```bash
# Вхід центру доступний і вимагає авторизацію (очікується 401)
curl -s -o /dev/null -w '%{http_code}\n' https://telemetry.example.com/v1/logs
# Конфіги агентів валідні
/usr/local/bin/otelcol-contrib validate --config=$AGENT/collector.yaml
/usr/local/bin/vmagent-prod -promscrape.config=$AGENT/scrape.yml -promscrape.config.dryRun
# Служби активні
systemctl is-active observability-$PROJECT-collector observability-$PROJECT-vmagent
sudo journalctl -u observability-$PROJECT-collector --since '5 minutes ago' --no-pager
# FPM отримав оточення
sudo -u $DEPLOY $AGENT/run-with-telemetry /usr/bin/php$PHPV -r 'echo getenv("OTEL_SERVICE_NAME"), PHP_EOL;'
```

Порти не конфліктують: `ss -ltnp | grep -E '4318|8429|8081|8082|8888'`.

Після запуску пройдіть [перевірки підключення](../project-checks.md).

## 5. Запуск агентів у контейнерах

### Docker

Повна інструкція — [Docker-інфраструктура](docker-installation.md). Коротко:

```bash
cd $AGENT
docker compose config --quiet
docker compose up -d
```

Оточення PHP: об'єднайте `docker.fragment.yml` комплекту з Compose застосунку (env_file `php.env` + монтування `php-fpm.conf`, змінна `PHP_FPM_CONFIG_DIR`), перестворіть PHP-служби. Для `infrastructure` заповніть `REDIS_ADDR`, `MYSQL_ADDRESS`, `PHP_FPM_SCRAPE_URI`, `OPENSEARCH_URI` в `.env` і запустіть `docker compose --profile infrastructure --profile mysql up -d`.

### Kubernetes

```bash
kubectl -n $PROJECT create secret generic observability-write \
  --from-file=INGEST_TOKEN=write-token --dry-run=client -o yaml | kubectl apply -f -
kubectl apply --dry-run=server -f kubernetes.json
kubectl apply -f kubernetes.json
kubectl -n $PROJECT rollout status statefulset/observability
```

Потрібні namespace магазину, default StorageClass і CNI з NetworkPolicy. Для файлових журналів — `log_pvc` у YAML центру. Оточення PHP: `application.patch.json` на Deployment FPM; для CLI-контейнерів — аналогічні патчі з оточенням `php.env`.

## Нештатні ситуації

- **Без `bin/` у комплекті** — встановіть `otelcol-contrib` і `vmagent-prod` в `/usr/local/bin/` самостійно (версії — `config/service-templates.yaml` центру); для `infrastructure` так само потрібні експортери.
- **Друге середовище на тому ж хості** — розділіть порти в `collector.yaml`/юнітах і `state_root`.
- **Другий вузол середовища** — повторіть кроки 2–4 з іншим `node_name` (новий комплект через меню середовища).
- **Magento в production-режимі без збірки** — `setup:upgrade` видаляє згенеровані файли; увімкніть DI/static-content збірку або виконайте деплой своїм pipeline.
