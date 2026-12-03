# Видалення observability-агентів із сервера магазину

Інструкція для нативної (systemd) установки. На сервері може бути кілька магазинів — прибираємо тільки один, решту не чіпаємо.

Почніть зі звіту, який підготує змінні для команд цієї інструкції. Видалення агентів з VPS не прибирає центральні перевірки, правила чи доступи середовища. Повідомте адміністратора центру, якщо середовище також потрібно зняти з моніторингу.

## 1. Отримайте звіт

`observability-agent uninstall-plan` із комплекту читає збережені параметри установки і друкує все, що було встановлено і змінено для цього проєкту: служби, шляхи конфігів, Composer-пакети. Нічого не видаляє.

```bash
sudo /opt/observability/shop-stage/observability-agent uninstall-plan
```

Перший розділ звіту — «Змінні для команд інструкції». Перенесіть фактичні значення з вашого звіту. Якщо `CONSUMERS` або `UNITS` містять кілька назв через пробіл, візьміть усе значення в лапки:

```bash
PROJECT=shop-stage
AGENT=/opt/observability/shop-stage
DEPLOY=deploy
CONSUMERS="shop-consumer.service shop-cron.service"
UNITS="observability-shop-stage-collector.service observability-shop-stage-vmagent.service"
NGINX_VHOST=/etc/nginx/sites-enabled/shop-stage
NGINX_MAIN=/etc/nginx/nginx.conf
```

Що це:
- `PROJECT` — назва проєкту, обрана при установці;
- `AGENT` — каталог, куди розпакований комплект агентів;
- `DEPLOY` — користувач Linux, від якого працює Magento;
- `CONSUMERS` — служби Magento, які обробляють чергу повідомлень (`bin/magento queue:consumers:start`). Порожньо, якщо таких немає;
- `GROUPS` — те саме для Supervisor, якщо черги запускаються через нього, а не systemd;
- `UNITS` — усі служби агентів цього проєкту (collector, vmagent, шлюзи, збирачі метрик), знайдені на сервері; ними користується крок 5;
- `NGINX_MAIN` — головний конфіг Nginx; там блок у `http`-контексті;
- `NGINX_VHOST` — файл конфігу вашого домену (vhost); там блок у `server`-контексті. Назва файлу — не nginx.conf, а файл під домен магазину, наприклад `/etc/nginx/sites-enabled/houtenbouwmaterialen-stage`.

Далі команди копіюються як є.

## 2. Видаліть Magento-модулі (штатний composer-реліз)

```bash
cd /srv/shop/current        # корінь Magento
php bin/magento maintenance:enable
OTEL_PHP_AUTOLOAD_ENABLED=false composer remove perspective/module-observability-otel
OTEL_PHP_AUTOLOAD_ENABLED=false php bin/magento module:status
OTEL_PHP_AUTOLOAD_ENABLED=false php bin/magento module:disable \
  Perspective_ObservabilityOtel Perspective_Observability        # PHP 8.1+
# або для PHP 7.4–8.0:
# OTEL_PHP_AUTOLOAD_ENABLED=false php bin/magento module:disable \
#   Perspective_ObservabilityCompat Perspective_Observability
php bin/magento setup:upgrade
php bin/magento setup:di:compile
php bin/magento cache:flush
```

`OTEL_PHP_AUTOLOAD_ENABLED=false` обов'язковий у кожній PHP-команді цього кроку — без нього видалення пакета ламає магазин до завершення оновлення.

Maintenance не вимикайте — це робиться в кроці 4.

## 3. Приберіть сліди агента з конфігів магазину

Майстер додавав шматки в конфіги магазину. Кожен обмежений парою маркерів `# observability … begin/end` — видаляйте тільки блок між маркерами, решту файлів не чіпайте.

**FPM** — два файли в каталозі пулів PHP:

```bash
sudo rm -- /etc/php/8.3/fpm/pool.d/zz-observability-$PROJECT.conf \
           /etc/php/8.3/fpm/pool.d/zz-observability-status-$PROJECT.conf
```

**Cron** — зніміть обгортку з команди Magento, повернувши оригінальний рядок:

```bash
sudo crontab -u $DEPLOY -e
```

Було:  `/opt/observability/shop-stage/run-with-telemetry /bin/sh -c '* * * * * php /srv/shop/current/bin/magento cron:run …'`
Стало: `* * * * * php /srv/shop/current/bin/magento cron:run …`

(нативний OTel-адаптер використовував обгортку `run-with-request-otel`). Інші рядки не змінюйте.

**Черги Magento.** Для кожної служби черг майстер клавав поруч із її unit-файлом маленький конфіг-додаток `/etc/systemd/system/<служба>.d/observability-$PROJECT.conf`, який передавав у PHP змінні трасування. Видаліть ці додатки — самі служби черг залишаються:

```bash
for unit in $CONSUMERS; do
  sudo rm -- /etc/systemd/system/$unit.d/observability-$PROJECT.conf
done
```

Якщо черги під Supervisor — у його конфігу (шлях дає звіт) зніміть префікс `$AGENT/run-with-telemetry ` перед командами черг цього магазину.

**Nginx** — блоки agent'a живуть у двох різних файлах, обидва треба перевірити:

- у `NGINX_MAIN` (головний конфіг, `http`-контекст) — блок `# observability $PROJECT http begin … end` та, якщо було, `http-status begin … end`;
- у `NGINX_VHOST` (файл конфігу під ваш домен, наприклад `/etc/nginx/sites-enabled/houtenbouwmaterialen-stage`, `server`-контекст) — блок `# observability $PROJECT server begin … end`. Саме цей файл найчастіше забувають: помилка `open() … nginx-rum.conf failed in /etc/nginx/sites-enabled/<ваш домен>` означає, що цей блок ще не видалений.

Видаляйте блок повністю: обидва рядки-маркери, весь вміст між ними і рядок `include` всередині.

Це треба зробити до видалення каталогу агентів (крок 6): `include` посилається на файл усередині каталогу, і з видаленим каталогом `nginx -t` падає. Якщо каталог уже видалений — видаліть блоки зараз, це прибере помилку.

## 4. Перезапустіть і перевірте магазин

```bash
sudo php-fpm8.3 -t -y /etc/php/8.3/fpm/php-fpm.conf
sudo systemctl restart php8.3-fpm.service
sudo nginx -t -c /etc/nginx/nginx.conf
sudo nginx -s reload -c /etc/nginx/nginx.conf
for unit in $CONSUMERS; do sudo systemctl restart $unit; done
for g in $GROUPS; do sudo supervisorctl update $g && sudo supervisorctl restart "$g:*"; done
php bin/magento maintenance:disable
```

Відкрийте магазин, REST, дочекайтесь cron. Далі — тільки після перевірки.

## 5. Зупиніть і видаліть служби агентів

Змінна `UNITS` зі звіту містить усі служби агентів цього проєкту — collector, vmagent, шлюзи та збирачі метрик (exporter'и: node, redis, mysql тощо), які реально встановлені. Глушиться все однією командою:

```bash
sudo systemctl disable --now $UNITS
sudo rm -- /etc/systemd/system/$UNITS
sudo systemctl daemon-reload
```

Після видалення юнітів systemd більше не керує процесами — перевірте, що жоден не залишився живим (процеси від користувача `observa*`):

```bash
ps aux | grep -E 'observa|exporter|otelcol|vmagent' | grep -v grep
```

Якщо процеси лишилися — їх юніти вже видалені, systemd їх не зупинить. Зніміть їх вручну:

```bash
sudo pkill -u observability
```

Після цього повторна перевірка `ps aux | grep -E 'observa'` має бути порожньою.

Маску `observability-*` без slug у командах не використовуйте — зачепите сусідні проєкти на тому ж сервері.

## 6. Видаліть каталоги

```bash
sudo rm -r -- $AGENT /var/lib/observability-$PROJECT /var/lib/observability-setup/$PROJECT
```

`/var/lib/observability-$PROJECT` — буфер ще не надісланих у центр даних; видаляються. Батьківські каталоги не чіпайте: вони спільні.

## 7. PHP-розширення (необов'язково)

Пропустіть, якщо плануєте перевстановлення — майстер перевикористає наявні розширення.

```bash
sudo rm -- /etc/php/8.3/cli/conf.d/99-observability-$PROJECT.ini \
           /etc/php/8.3/fpm/conf.d/99-observability-$PROJECT.ini
sudo systemctl restart php8.3-fpm.service
php -m
```

Файли `.so` (`opentelemetry.so`, `excimer.so`) видаляйте з каталогу `php-config --extension-dir` тільки якщо їх не використовує інший застосунок.

## 8. ACL на журнали (необов'язково)

```bash
sudo setfacl -R -x u:observability /srv/shop/current/var/log
sudo setfacl -x d:u:observability /srv/shop/current/var/log
```

## Особливі випадки

### Приватний PHP (isolated FPM)

Якщо установлення використовувало isolated FPM, магазин обслуговувала окрема служба `observability-$PROJECT-php.service` (секція звіту «PHP runtime магазину»), а не системний FPM.

1. У vhost Nginx поверніть колишній `fastcgi_pass` — сокет/порт вашого системного PHP. Оригінали файлів збережені установником у `/var/lib/observability-setup/$PROJECT/backups/` (підкаталог з датою).
2. Приберіть `PHPRC` і `PHP_INI_SCAN_DIR` з cron і служб черг.
3. Перезапустіть Nginx, перевірте магазин на системному PHP.
4. Тоді:

```bash
sudo systemctl disable --now observability-$PROJECT-php.service
sudo rm -- /etc/systemd/system/observability-$PROJECT-php.service
sudo systemctl daemon-reload
```

### RabbitMQ

У конфіг брокера видаліть блок `# observability $PROJECT rabbitmq-prometheus begin … end`. Plugin `rabbitmq_prometheus` вимикайте (`rabbitmq-plugins disable`) лише якщо ним не користується інший моніторинг.

### MySQL-користувач моніторингу

Якщо створювався окремий користувач і він більше не потрібен:

```sql
DROP USER 'observability'@'127.0.0.1';
```

## Перевстановлення

Розпакуйте новий комплект, `sudo agent/observability-agent setup`. Дані проєкту в центрі (Grafana, траси, метрики) зберігаються.
