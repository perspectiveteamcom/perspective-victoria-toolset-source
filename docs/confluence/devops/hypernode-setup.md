# Підключення Hypernode до моніторингу

Режим `hypernode` запускає агенти через Supervisor від користувача `app`. Для приймання конкретного магазину перевірте джерела даних і PHP на staging. Доступність служб, розширень і конфігурацій залежить від вузла та прав `app`.

## Підготовка в центрі

У майстрі створіть середовище з `runtime: hypernode`, вкажіть домен магазину, HTTPS-адресу центру, фактичний каталог Magento та унікальне ім’я вузла. Типовий `agent_root` — `/data/web/observability-<slug>`. Виберіть архітектуру сервера магазину й функції збору. Майстер підготує комплект, зареєструє перевірки й правила в центрі та експортує архів `agent/`. [Меню центрального майстра](central-instance/shell-manager.md) · [Ручна генерація](project-installation/project-installation-manual.md#1-центральний-сервер)

## Встановлення на Hypernode

Увійдіть як `app`, перенесіть експортований архів та файл `.sha256` у приватний каталог і підставте його назву:

```bash
umask 077
ARCHIVE=shop-stage-XXXXXXXX.tar.gz
sha256sum -c "$ARCHIVE.sha256" &&
    tar -xzf "$ARCHIVE" &&
    ./agent/observability-agent hypernode preflight --bundle ./agent
```

Preflight перевіряє Supervisor, контрольні суми, доступ до Magento й каталогу агентів, доступність HTTPS та вільні локальні порти. Якщо перевірки пройшли, виконайте:

```bash
./agent/observability-agent hypernode install --bundle ./agent
./agent/observability-agent hypernode status --root /data/web/observability-shop-stage
```

Підставте фактичний `agent_root` у команді стану. Агенти запускаються як програми `observability-<slug>-<компонент>` через конфігурацію в `/data/web/supervisor/`. Комплекти встановлюються в `<agent_root>/releases/`, а `releases/current` вказує на активний реліз. Черги, позиції читання журналів і журнали агентів лежать у `<agent_root>/state/`.

## Magento та перевірка доставки

Підключіть [Magento-пакети](project-installation/magento-installation.md) і оточення потрібних процесів PHP за отриманим `agent/README.md`. Nginx-фрагмент для RUM застосуйте через доступний на вузлі механізм налаштування proxy. Перевірте окремо, що Collector читає фактичні файли журналів, а експортери мають доступ до обраних джерел. Для профілів потрібен Excimer у процесах, які профілюються.

Перевірте `hypernode status` і свіжі метрики та журнали в центрі. Для кожної додаткової функції підтвердьте її дані окремо. Центральні HTTP- і браузерні перевірки використовують публічну адресу магазину. Їхні результати не підтверджують доставку даних з Hypernode. [Перевірка підключення](project-checks.md)

## Оновлення й відкат

Перевірте контрольну суму нового архіву та розпакуйте його в окремий каталог. Підставте актуальний `agent_root`:

```bash
./agent/observability-agent hypernode upgrade --bundle ./agent
./agent/observability-agent hypernode status --root /data/web/observability-shop-stage
```

Для відкату агентів виконайте:

```bash
./agent/observability-agent hypernode rollback --root /data/web/observability-shop-stage
```

Перевірте статус і свіжість даних після перемикання. Відкат агентів перемикає їхній реліз. Зміни Magento або Nginx відкочуйте відповідним процесом розгортання магазину.
