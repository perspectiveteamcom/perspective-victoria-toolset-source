# Користувач MySQL для моніторингу

Виконується до вибору MySQL у проєктному майстрі. Майстер налаштовує `mysqld_exporter`, але не створює користувачів БД. Linux-користувач `observability` та користувач MySQL — різні речі.

Один раз задайте змінні:

```bash
DBUSER=observability     # ім'я користувача моніторингу; назва не обов'язкова
DBHOST=127.0.0.1         # адреса БД, яку вводите в майстрі (host:port)
PROJECT=shop-stage       # slug проєкту (для команд systemd)
```

## 1. Створіть обліковий запис

Адміністратор БД виконує через свій адміністративний доступ:

```sql
CREATE USER '$DBUSER'@'127.0.0.1'
  IDENTIFIED BY '<окремий випадковий пароль>'
  WITH MAX_USER_CONNECTIONS 3;
GRANT PROCESS, REPLICATION CLIENT, SELECT ON *.* TO '$DBUSER'@'127.0.0.1';
SHOW GRANTS FOR '$DBUSER'@'127.0.0.1';
```

Профіль прав — рекомендований авторами [mysqld_exporter](https://github.com/prometheus/mysqld_exporter#required-grants). Головна частина після `@` — адреса клієнта exporter, яку бачить сервер БД. Для БД на тому ж сервері це `127.0.0.1`.

## 2. Перевірте доступ із сервера магазину

Тією ж машиною і протоколом, що й exporter:

```bash
mariadb --no-defaults --protocol=TCP -h 127.0.0.1 -P 3306 -u $DBUSER -p \
  -e 'SELECT USER(), CURRENT_USER(); SHOW GLOBAL STATUS LIKE "Threads_connected";'
```

Для MySQL — `mysql` замість `mariadb`. Має повернути рядок з правами і `Threads_connected`. Це фінальна перевірка: далі пароль вводиться в майстрі.

## 3. Вкажіть у майстрі

У «Підготувати сервер і PHP» виберіть `mysql` у переліку метрик і введіть: адресу (`127.0.0.1:3306`), ім'я (`$DBUSER`), пароль. Майстер перед установкою запустить перевірочний exporter на тимчасовому порту і вимагатиме `mysql_up=1` та успіх усіх collectors — невірний пароль зупинить підготовку до зміни конфігів.

Облікові дані зберігаються на сервері магазину: `<agent_root>/exporters/mysql-exporter.cnf` (`0640`) і приватний `settings.json` (`0600`). У центр пароль не потрапляє.

## 4. Перевірте результат

```bash
sudo systemctl restart observability-$PROJECT-mysql.service
curl -fsS http://127.0.0.1:9104/metrics | grep -E '^(mysql_up|mysql_exporter_collector_success)'
```

Очікується `mysql_up 1` і `1` для кожного `mysql_exporter_collector_success`. У Grafana `up{job="mysql"}=1` — це лише доступність exporter; `mysql_up=0` означає, що exporter не зміг підключитися до БД.

## Чи можна користувача Magento?

Технічно так, але прав Magento на одну базу недостатньо, а розширення прав основного користувача магазину заради exporter змішує доступ застосунку й моніторингу. Створіть окремого користувача.

## Нештатні ситуації

**`Access denied` при перевірці, хоча пароль правильний.** Для Linux MariaDB `'user'@'localhost'` і `'user'@'127.0.0.1'` — різні облікові записи. Перевірте:

```sql
SELECT User, Host, plugin FROM mysql.user WHERE User = '$DBUSER';
```

Якщо є лише `localhost` — створіть окремий `'user'@'127.0.0.1'` із TCP-паролем, пароль socket-запису не чіпайте.

**`Connection refused`.** Адреса або listener; не доводить зупинку БД. Перевірте, що MySQL слухає TCP на потрібній адресі (`ss -ltnp | grep 3306`).

**БД на окремому сервері.** `@` — адреса клієнта exporter, яку бачить сервер БД (з урахуванням NAT), не адреса БД. Firewall має пропускати з цього вузла; не використовуйте `%`. TLS для віддаленої БД налаштуйте у `[client]` `mysql-exporter.cnf` за політикою БД — майстер TLS-параметри не запитує.

**Exporter пише `using password: NO`.** Конфіг exporter не заповнений паролем — введіть перевірений пароль у майстрі. Для вже встановленого exporter виправте `exporters/mysql-exporter.cnf` (`[client]` + `mysql_password`), збережіть права `0640`, перезапустіть тільки його.

**Окремий collector повертає `0` при `mysql_up=1`.** Недостатні права для цього collector; причину шукайте в `journalctl -u observability-$PROJECT-mysql.service`. Вужчі права можливі — якщо вони покривають обраний набір collectors; тоді широкий `SELECT ON *.*` не потрібен.

**Спільний користувач уже існує.** Перевірте `SHOW GRANTS` і хто ним користується, перш ніж змінювати пароль. Використайте його, якщо прав достатньо.
