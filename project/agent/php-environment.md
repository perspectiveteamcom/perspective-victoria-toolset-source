# Підготовка PHP та підключення php.env до процесів

Ця інструкція потрібна для процесів PHP із трасуванням. Підготуйте їхні PHP-розширення і підключіть `php.env` за розділом свого runtime. Збірки з версією Magento-модуля з поточного комплекту використовують звичайний `composer install` зі спільного lock-файла. Нижче `shop-stage` є назвою проєкту, а `/opt/observability/shop-stage` є його `agent_root`. Замініть ці два значення на свої в усіх командах.

`php.env` містить змінні на кшталт `OTEL_SERVICE_NAME` та адреси локального Collector. PHP має отримати їх у своє оточення під час запуску. Копіювання файла поряд із Magento цього не робить. Не додавайте його вміст до `php.ini`.

| Файл комплекту | Для чого він потрібен |
| --- | --- |
| `php.env` | Значення змінних для PHP. Його читає systemd, Docker Compose або native-обгортка |
| `php-fpm.conf` | Рядки `env[...]` для вибраного FPM-пулу; дозволяють передати змінні робочим процесам |
| `php-fpm.service.override.conf` | Лише native: systemd drop-in з `EnvironmentFile=/opt/observability/shop-stage/php.env` |
| `run-with-telemetry` | Native-обгортка: читає `php.env`, експортує змінні й запускає команду, передану після неї |
| `php-extensions.ini` | Окремий список PHP-розширень. Це не файл змінних оточення |

Виконайте лише розділ свого способу запуску. Вебзапити, cron і consumer можуть працювати в різних процесах; налаштування FPM не поширюється на CLI.

## Перед Composer: установіть PHP-розширення

`./observability-agent install-native` установлює Collector, vmagent та їхні служби. PHP магазину адміністратор готує окремо. Наявність файла `php-extensions.ini` у комплекті також не встановлює розширення.

| Варіант модуля | Що потрібно у PHP |
| --- | --- |
| Серверне трасування Otel (PHP 8.1+) | Установлене й увімкнене `opentelemetry` версії з комплекту |
| Otel 1.x / Compat, PHP 7.4-8.0 | `curl`; нативне `opentelemetry` для цього адаптера не потрібне |
| Збір CPU-профілів | Додатково `excimer` |

`protobuf` є необов'язковим прискорювачем серіалізації для Otel 2.x. Встановлюйте й вмикайте його, якщо він входить у ваш PHP-образ; відсутність `protobuf` не спричиняє наведену нижче помилку Composer. Не копіюйте весь `php-extensions.ini` у PHP, доки не встановлені всі перелічені в ньому розширення.

Якщо Composer пише `require ext-opentelemetry ^1.4 -> it is missing`, перевірте залежності Magento за [інструкцією Composer](https://github.com/perspectiveteamcom/perspective-victoria-toolset-source/blob/main/docs/confluence/devops/project-installation/magento-installation.md#передумови).

### Native: Debian/Ubuntu, PHP 8.1+

Приклад нижче — PHP 8.3; для 8.1/8.2 замініть цифри версії в назвах пакетів, бінарників і шляхах. ext-opentelemetry ставиться з PECL починаючи з PHP 8.1.

Команди призначені для PHP із пакетів Debian/Ubuntu з `/usr/bin/php8.3`, `/usr/bin/phpize8.3`, `/usr/bin/php-config8.3` та `/etc/php/8.3/`. Для іншої версії PHP підставте її в усі назви пакетів, бінарників і шляхи. Для PHP з панелі керування чи іншої ОС використовуйте його власні build tools та ini-каталоги.

Працюйте на сервері магазину під користувачем розгортання. Перевірте, який PHP використовуватиме Composer:

```bash
php8.3 -v
php8.3 --ini
```

Установіть інструменти збірки саме для цього PHP із того самого репозиторію пакетів, що й чинний PHP магазину:

```bash
sudo apt-get update
sudo apt-get install php8.3-dev build-essential autoconf pkg-config ca-certificates curl
phpize8.3 --version
php-config8.3 --version
```

Згенерований `agent/php-versions.json` задає перевірені версії розширень. Читайте його з розпакованого комплекту в домашньому каталозі, який залишили на кроці встановлення агентів. У цьому прикладі він лежить у `~/observability-incoming/shop-stage/agent/`.

Завантажте та зберіть OpenTelemetry. Виконуйте цей блок у Bash; тимчасовий каталог створюється автоматично, а `set -e` зупиняє блок при помилці:

```bash
(
  set -eu
  OBS_OTEL_VERSION=$(php8.3 -r '$v=json_decode(file_get_contents($argv[1]),true,512,JSON_THROW_ON_ERROR); if (empty($v["opentelemetry"])) { fwrite(STDERR,"No opentelemetry version in this bundle\n"); exit(1); } echo $v["opentelemetry"];' \
    "$HOME/observability-incoming/shop-stage/agent/php-versions.json")
  OBS_OTEL_BUILD=$(mktemp -d)
  curl --fail --show-error --location \
    "https://pecl.php.net/get/opentelemetry-${OBS_OTEL_VERSION}.tgz" \
    --output "$OBS_OTEL_BUILD/opentelemetry.tgz"
  tar -xzf "$OBS_OTEL_BUILD/opentelemetry.tgz" -C "$OBS_OTEL_BUILD"
  cd "$OBS_OTEL_BUILD/opentelemetry-${OBS_OTEL_VERSION}"
  phpize8.3
  ./configure --with-php-config=/usr/bin/php-config8.3
  make -j2
  sudo make install
)
```

Явні `phpize8.3` та `php-config8.3` потрібні, щоб на сервері з кількома PHP зібрати розширення для потрібного ABI. Такий спосіб збірки описаний у [документації PHP](https://www.php.net/manual/en/install.pecl.phpize.php).

Увімкніть встановлене розширення окремо для CLI та FPM:

```bash
printf '%s\n' 'extension=opentelemetry.so' | sudo tee /etc/php/8.3/mods-available/opentelemetry.ini >/dev/null
sudo phpenmod -v 8.3 -s cli opentelemetry
sudo phpenmod -v 8.3 -s fpm opentelemetry
php8.3 --ri opentelemetry
sudo /usr/sbin/php-fpm8.3 -i | sed -n '/^opentelemetry$/,+5p'
```

CLI має показати версію з комплекту, а новий процес FPM має містити секцію `opentelemetry`. Ця перевірка не означає, що вже запущені FPM-процеси завантажили розширення. Якщо Composer оновлює `vendor/`, який зараз використовує сайт, спочатку перевірте конфігурацію та перезапустіть FPM:

```bash
sudo php-fpm8.3 -t && sudo systemctl restart php8.3-fpm.service
```

Використовуйте службу й конфігурацію свого магазину. Native-майстер робить це в підготовці, до Composer. Лише після успішного перезапуску встановлюйте пакет у робочий `vendor/`: автозавантаження може викликати `OpenTelemetry\Instrumentation\hook()` уже в наступному HTTP-запиті. Якщо збірка та застосунок працюють на різних серверах, установіть розширення на обох і оновіть FPM/consumers до переключення застосунку на новий реліз. Підключення `php.env` описано далі.

### Якщо вибрано profiles: установіть Excimer

Для того самого native PHP 8.3 зберіть Excimer із commit та SHA-256, записаних у комплекті. Інструменти збірки потрібні ті самі, що в попередньому розділі:

```bash
(
  set -eu
  OBS_EXCIMER_COMMIT=$(php8.3 -r '$v=json_decode(file_get_contents($argv[1]),true,512,JSON_THROW_ON_ERROR); if (empty($v["excimer_commit"])) { exit(1); } echo $v["excimer_commit"];' \
    "$HOME/observability-incoming/shop-stage/agent/php-versions.json")
  OBS_EXCIMER_SHA256=$(php8.3 -r '$v=json_decode(file_get_contents($argv[1]),true,512,JSON_THROW_ON_ERROR); echo $v["excimer_sha256"];' \
    "$HOME/observability-incoming/shop-stage/agent/php-versions.json")
  OBS_EXCIMER_BUILD=$(mktemp -d)
  curl --fail --show-error --location \
    "https://codeload.github.com/wikimedia/php-excimer/tar.gz/${OBS_EXCIMER_COMMIT}" \
    --output "$OBS_EXCIMER_BUILD/excimer.tar.gz"
  cd "$OBS_EXCIMER_BUILD"
  printf '%s  excimer.tar.gz\n' "$OBS_EXCIMER_SHA256" | sha256sum -c -
  mkdir source
  tar -xzf excimer.tar.gz -C source --strip-components=1
  cd source
  phpize8.3
  ./configure --with-php-config=/usr/bin/php-config8.3
  make -j2
  sudo make install
)
printf '%s\n' 'extension=excimer.so' | sudo tee /etc/php/8.3/mods-available/excimer.ini >/dev/null
sudo phpenmod -v 8.3 -s cli excimer
sudo phpenmod -v 8.3 -s fpm excimer
php8.3 --ri excimer
```

Якщо `profiles` не вибрано, пропустіть цей розділ. Для Compat з профілями використовуйте інструменти своєї версії PHP; OpenTelemetry при цьому встановлювати не потрібно.

### Docker, Kubernetes або Warden

Установіть розширення в PHP-образ, який запускає процеси з трасуванням. Для Debian-образу на базі офіційного `php:*` у комплекті є `Dockerfile.php`, який використовує версії з `php-versions.json`. Передайте чинний базовий образ проєкту через `PHP_BASE_IMAGE`, зберіть образ і використовуйте його для FPM та workers із трасуванням. Для Warden або іншого базового образу перенесіть встановлення розширень у його Dockerfile з відповідними package manager, build tools та ini-шляхами.

### Перевірка PHP для трасування

Виконайте перевірку в PHP або контейнері застосунку, який записуватиме траси.

```bash
php --ri opentelemetry
```

Для native PHP 8.3 використовуйте `php8.3 --ri opentelemetry`. Для старого адаптера Compat перевірте `php --ri curl`. Після встановлення Magento-модуля продовжуйте з розділу свого runtime нижче.

## Linux/systemd

### 1. Визначте службу й пул FPM

Команди виконуйте на сервері магазину. Подивіться назву служби:

```bash
systemctl list-unit-files --type=service 'php*fpm*'
```

Далі наведено приклад для Debian/Ubuntu з PHP 8.3:

| Параметр | Значення у прикладі | Де перевірити своє |
| --- | --- | --- |
| Служба FPM | `php8.3-fpm.service` | Результат попередньої команди |
| FPM-бінарник | `/usr/sbin/php-fpm8.3` | `systemctl cat php8.3-fpm.service`, рядок `ExecStart` |
| Каталог пулів | `/etc/php/8.3/fpm/pool.d` | Параметр `include` у головному FPM-конфігу з `ExecStart` |
| Пул цього магазину | `www` | Заголовок `[www]` у його файлі пулу |
| CLI PHP | `/usr/bin/php8.3` | Чинна команда cron/consumer; перевірте її через `-v` та `--ini` |
| Користувач Magento | `shop` | Власник чинного crontab або `User` служби consumer |

Якщо назва пулу інша, відкрийте `/opt/observability/shop-stage/php-fpm.conf` і замініть тільки заголовок `[www]` на неї. Наприклад, для пулу `[store]` потрібен заголовок `[store]`. Не створюйте новий пул замість наявного. Для prod і staging в одній службі FPM оберіть пул магазину в native-майстрі. Після Composer запустіть `sudo ./observability-agent setup --finish`. Майстер завантажить розширення для служби, запише `env[...]` тільки у вибраний пул та перевірить його через чинний сокет. Під час перезапуску коротко перезапустяться всі пули цієї служби.

### 2. Підключіть оточення до FPM

Ручний приклад нижче призначений для служби `php8.3-fpm` з єдиним пулом `www`.

```bash
cd /opt/observability/shop-stage
sudo install -d /etc/systemd/system/php8.3-fpm.service.d
sudo install -m 0644 php-fpm.service.override.conf \
  /etc/systemd/system/php8.3-fpm.service.d/observability.conf
sudo install -m 0644 php-fpm.conf \
  /etc/php/8.3/fpm/pool.d/zz-observability.conf
sudo /opt/observability/shop-stage/run-with-telemetry /usr/sbin/php-fpm8.3 -t
```

Після успішної перевірки конфігурації:

```bash
sudo systemctl daemon-reload
sudo systemctl restart php8.3-fpm.service
systemctl is-active php8.3-fpm.service
systemctl show php8.3-fpm.service --property=EnvironmentFiles
```

Очікується `active` і шлях до `/opt/observability/shop-stage/php.env`. Drop-in передає змінні головному процесу FPM, а файл пулу передає їх workers. [FPM за замовчуванням очищає оточення workers](https://www.php.net/manual/en/install.fpm.configuration.php), тому потрібні обидва файли.

### 3. Перевірте обгортку CLI

Виконайте від користувача Magento:

```bash
sudo -u shop /opt/observability/shop-stage/run-with-telemetry /usr/bin/php8.3 -r \
  'echo getenv("OTEL_SERVICE_NAME"), PHP_EOL, getenv("OTEL_EXPORTER_OTLP_ENDPOINT"), PHP_EOL;'
```

Очікується `shop-stage-magento` та `http://127.0.0.1:4318`. Ця команда перевіряє CLI-оточення; роботу FPM далі перевіряють вебзапитом і його даними у Grafana.

### 4. Змініть чинну команду cron

Відкрийте crontab того користувача, від якого вже працює Magento:

```bash
sudo crontab -u shop -e
```

Збережіть розклад, аргументи, перенаправлення журналу та блокування вашого завдання. Додайте обгортку безпосередньо перед PHP. Наприклад, чинний рядок:

```cron
* * * * * /usr/bin/php8.3 /srv/shop/current/bin/magento cron:run >> /srv/shop/current/var/log/cron.log 2>&1
```

має стати:

```cron
* * * * * /opt/observability/shop-stage/run-with-telemetry /usr/bin/php8.3 /srv/shop/current/bin/magento cron:run >> /srv/shop/current/var/log/cron.log 2>&1
```

Замініть наявний рядок, не додавайте його копію. Якщо crontab генерує ваш deployment, внесіть цю саму зміну до його шаблона. Нове оточення отримає наступний запуск; перезапуск служби cron не потрібен. Те саме правило застосуйте до інших PHP-команд Magento у цьому crontab.

### 5. Підключіть consumer

Якщо consumer працює через systemd, візьміть його чинну назву з `systemctl list-units --type=service`. Для прикладу `shop-consumer.service`:

```bash
sudo install -d /etc/systemd/system/shop-consumer.service.d
sudo install -m 0644 /opt/observability/shop-stage/php-fpm.service.override.conf \
  /etc/systemd/system/shop-consumer.service.d/observability.conf
sudo systemctl daemon-reload
sudo systemctl restart shop-consumer.service
systemctl is-active shop-consumer.service
```

Цей drop-in містить тільки `EnvironmentFile`, тому підходить і для CLI-служби. Він зберігає її користувача, команду, аргументи й правила перезапуску.

Якщо consumer запускає Supervisor, змініть `command` у його чинному `[program:...]`. Приклад:

```ini
[program:shop-consumer]
command=/opt/observability/shop-stage/run-with-telemetry /usr/bin/php8.3 /srv/shop/current/bin/magento queue:consumers:start async.operations.all
```

Залиште свої назву consumer, аргументи та решту параметрів програми. Застосуйте зміну тільки цієї програми:

```bash
sudo supervisorctl reread
sudo supervisorctl update shop-consumer
```

Якщо надалі зміниться лише вміст `php.env`, виконайте `sudo supervisorctl restart 'shop-consumer:*'`. Для systemd після такої зміни потрібен `restart` FPM і кожної CLI-служби, яка читає цей файл.

## Docker Compose

Команди цього розділу виконуйте на сервері магазину. У прикладі застосунок має `/srv/shop/current/compose.yaml` зі службами `php-fpm`, `cron` і `queue`; агенти встановлені окремо в `/opt/observability/shop-stage`.

### 1. Підготуйте fragment застосунку

З каталогу застосунку подивіться назви служб:

```bash
cd /srv/shop/current
docker compose config --services
```

Відкрийте `/opt/observability/shop-stage/docker.fragment.yml`. У ньому вже є `env_file` для `php-fpm` і монтування конфігурації пулу. Якщо FPM-служба має іншу назву, замініть ключ `services.php-fpm` на неї. У `php-fpm.conf` замініть `[www]`, якщо ваш пул має іншу назву.

У наявному `.env` застосунку задайте каталог пулів усередині PHP-контейнера. Для офіційного образу `php:*-fpm` це:

```dotenv
PHP_FPM_CONFIG_DIR=/usr/local/etc/php-fpm.d
```

Для образу з іншим шляхом візьміть каталог із `include` його `php-fpm.conf`, наприклад `/etc/php-fpm.d`. Значення стосується контейнера, а не хоста.

Якщо cron і consumer працюють в окремих службах, додайте до того самого `services` у fragment:

```yaml
  cron:
    env_file:
      - /opt/observability/shop-stage/php.env
  queue:
    env_file:
      - /opt/observability/shop-stage/php.env
```

Назви `cron` і `queue` мають збігатися з результатом `config --services`; відсутні служби не додавайте. Якщо ці команди запускаються через `docker compose exec` у `php-fpm`, вони вже успадкують оточення цього контейнера. У служб не повинно бути старих `OTEL_*` або `OBSERVABILITY_*` у секції `environment`, які перекривають потрібні значення з `env_file`.

### 2. Перевірте й застосуйте конфігурацію

З каталогу застосунку, для прикладу з трьома службами:

```bash
docker compose -f compose.yaml -f /opt/observability/shop-stage/docker.fragment.yml config --quiet
docker compose -f compose.yaml -f /opt/observability/shop-stage/docker.fragment.yml \
  up -d --no-deps --force-recreate php-fpm cron queue
```

Якщо ваш застосунок уже використовує кілька Compose-файлів, залиште всі його чинні `-f` і додайте fragment останнім. Використовуйте цей самий список у наступних командах розгортання. Звичайний `docker compose restart` [не підхоплює змінні нового оточення](https://docs.docker.com/reference/cli/docker/compose/restart/).

Перевірте значення у кожній PHP-службі, замінюючи `php-fpm` її назвою:

```bash
docker compose -f compose.yaml -f /opt/observability/shop-stage/docker.fragment.yml \
  exec -T php-fpm php -r \
  'echo getenv("OTEL_SERVICE_NAME"), PHP_EOL, getenv("OTEL_EXPORTER_OTLP_ENDPOINT"), PHP_EOL;'
```

Очікується `shop-stage-magento` та `http://observability-collector:4318`. Ця перевірка читає оточення контейнера; файл пулу потрібен окремо для FPM workers.

## Warden

Виконуйте команди з каталогу магазину, де лежать `.env` і `.warden/`. Агенти вже мають працювати через Compose з `/opt/observability/shop-stage`.

1. Відкрийте `/opt/observability/shop-stage/warden.fragment.yml` і файл магазину `.warden/warden-env.yml`.
2. Якщо `.warden/warden-env.yml` ще немає, створіть його копіюванням fragment. Якщо він є, перенесіть записи `environment` та `volumes` для відповідних служб у його чинний `services`. Не замінюйте весь файл: він може містити налаштування магазину. Warden [автоматично підключає цей файл](https://docs.warden.dev/environments/customizing.html).
3. Fragment уже містить значення з `php.env`. Якщо надалі змінюєте їх, оновлюйте відповідні записи `environment` у `.warden/warden-env.yml`. Саме редагування окремого `php.env` тут не змінить контейнер.
4. Перевірте, що монтування `php-fpm.conf` веде до `/etc/php-fpm.d/zz-observability.conf`, а його заголовок відповідає пулу магазину. Для окремих cron/consumer-служб скопіюйте той самий блок `environment` зі служби `php-fpm`; конфігурація пулу їм не потрібна. `php-debug` у fragment має вимкнену інструментацію.
5. Перевірте й перестворіть PHP-контейнер:

```bash
warden env config --quiet
warden env up -d --no-deps --force-recreate php-fpm
warden env exec -T php-fpm php -r \
  'echo getenv("OTEL_SERVICE_NAME"), PHP_EOL, getenv("OTEL_EXPORTER_OTLP_ENDPOINT"), PHP_EOL;'
```

Очікується `shop-stage-magento` та `http://observability-collector:4318`. До команди `up` додайте назви окремих cron/consumer-служб, якщо ви змінили і їхнє оточення. Команди Magento всередині Warden запускайте через `warden env exec -T php-fpm`, а не хостовий PHP.

## Kubernetes

Виконуйте цей розділ на машині з `kubectl`, доступом до namespace магазину та отриманим каталогом `agent/`. Агенти й ConfigMap `observability-config` уже мають бути встановлені. Приклад використовує namespace `shop-stage`, Deployment `shop-web` із контейнером `php-fpm`, Deployment `shop-consumer` і CronJob `shop-cron` із контейнером `php`.

### 1. Підключіть вебконтейнер

Подивіться фактичні назви:

```bash
kubectl -n shop-stage get deployments,cronjobs
kubectl -n shop-stage get deployment shop-web -o jsonpath='{.spec.template.spec.containers[*].name}'
```

Відкрийте згенерований `application.patch.json`. У `spec.template.spec.containers[0]` задайте фактичне `name` FPM-контейнера та `volumeMounts[0].mountPath` до його каталогу пулів. Типове значення: `/usr/local/etc/php-fpm.d/zz-observability.conf`. Значення `env` вже згенеровано; `service.instance.id` бере ім'я pod через Downward API. `metadata.labels` дозволяє pod звертатися до агентів через NetworkPolicy.

```bash
kubectl -n shop-stage patch deployment shop-web --type=strategic \
  --patch-file application.patch.json --dry-run=server -o name
kubectl -n shop-stage patch deployment shop-web --type=strategic \
  --patch-file application.patch.json
kubectl -n shop-stage rollout status deployment/shop-web
```

### 2. Підключіть CLI-контейнери

У каталозі `agent/` створіть два patch-файли з того самого оточення. У прикладі CLI-контейнер називається `php`; якщо назва інша, змініть її в рядку `container['name']` нижче. Якщо consumer і CronJob мають різні назви контейнерів, задайте їх окремо у відповідних отриманих файлах.

```bash
jq --arg name php '.spec.template | .spec.containers[0].name = $name |
  del(.spec.containers[0].volumeMounts, .spec.volumes) | {spec: {template: .}}' \
  application.patch.json > consumer.patch.json
jq '{spec: {jobTemplate: .}}' consumer.patch.json > cronjob.patch.json
kubectl -n shop-stage patch deployment shop-consumer --type=strategic \
  --patch-file consumer.patch.json --dry-run=server -o name
kubectl -n shop-stage patch cronjob shop-cron --type=strategic \
  --patch-file cronjob.patch.json --dry-run=server -o name
```

Після успішних перевірок повторіть обидві команди `patch` без `--dry-run=server -o name`, потім виконайте `kubectl -n shop-stage rollout status deployment/shop-consumer`. Зміна CronJob діє для наступних Jobs; уже запущені Jobs зберігають своє оточення.

### 3. Перевірте значення

```bash
kubectl -n shop-stage exec deployment/shop-web -c php-fpm -- php -r \
  'echo getenv("OTEL_SERVICE_NAME"), PHP_EOL, getenv("OTEL_EXPORTER_OTLP_ENDPOINT"), PHP_EOL;'
```

Очікується `shop-stage-magento` та `http://observability.shop-stage.svc.cluster.local:4318`. Збережіть зміни у Helm/Kustomize або іншому джерелі ваших manifests, інакше наступне розгортання може їх прибрати. Після зміни ConfigMap з конфігурацією FPM виконайте `kubectl -n shop-stage rollout restart deployment/shop-web`: [монтування через `subPath` не оновлює файл у вже запущеному контейнері](https://kubernetes.io/docs/tasks/configure-pod-container/configure-pod-configmap/#mounted-configmaps-are-updated-automatically).
