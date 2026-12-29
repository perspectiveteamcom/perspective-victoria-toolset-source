# Сповіщення Grafana у Slack на центральному сервері

Налаштуйте доставку один раз у центральній Grafana. Коли спрацює [стандартне правило проєкту](../project-instance/project-alerts.md), Grafana вибере маршрут за мітками алерту, застосує шаблони й надішле повідомлення в канал Slack. Наприклад, для OpenSearch у проєкті `shop-stage` повідомлення матимуть такі заголовки.

> 🔴 shop-stage · OpenSearch is unavailable
>
> 🟢 shop-stage · OpenSearch is back online

Ця інструкція стосується **Grafana-managed** правил у папках `Alerts · <проєкт>`. Для правил центру з `config/central-alerts.yml` і власних правил із `central/alerts.yml` діють [окремі маршрути Alertmanager](../../common/customization.md#маршрути-сповіщень). За замовчуванням вони ведуть у локальний `alert-sink`.

## 1. Підготуйте Grafana

- Після [встановлення центру](central-installation.md) підключіть через [майстер](shell-manager.md) хоча б один комплект проєкту. У **Alerting → Alert rules** перевірте, що є папка цього проєкту з правилами.
- У Grafana виберіть організацію з ID `1`. Потрібні права на перегляд шаблонів і керування контактними точками й політиками. Для наскрізної перевірки знадобиться право створити правило в тестовій папці.
- Відкрийте **Alerts & IRM → Alerting → Notification configuration**. Для шаблонів, контактних точок і політик виберіть той самий вбудований **Grafana Alertmanager**. У старіших версіях вкладки доступні безпосередньо в **Alerting**.
- Переконайтеся, що з контейнера `grafana-server` доступний вихідний HTTPS до `hooks.slack.com` для вебхука або `slack.com` для API. Slack не потребує вхідного доступу до Grafana. На серверах магазинів нічого змінювати не потрібно.

### Посилання з повідомлень

У `/opt/victoria/.env` задайте [повну адресу Grafana](https://grafana.com/docs/grafana/latest/setup-grafana/configure-grafana/#root_url), яку одержувачі відкривають у браузері, разом із префіксом шляху, якщо він є. Замініть домен на свій.

```dotenv
GRAFANA_ROOT_URL=https://grafana.example.com/
```

Якщо змінили адресу, у `/opt/victoria` запустіть `./observability` і виберіть **1. Центр: початкове налаштування та запуск**. Майстер застосує змінну `GF_SERVER_ROOT_URL` через Compose. Звичайний `docker compose restart` залишає попереднє оточення контейнера. Шаблон додає посилання в текст лише для HTTPS. Для приватної Grafana одержувачам потрібен звичний доступ до неї, наприклад через VPN.

## 2. Перевірте шаблони Observability Slack

У **Templates** (або **Contact points → Notification templates**) знайдіть групу **Observability Slack**. Майстер встановлює її разом із правилами проєкту. У групі мають бути чотири визначення.

| Шаблон | Призначення |
| --- | --- |
| `observability.slack.title` | Заголовок зі станом, проєктом і назвою проблеми |
| `observability.slack` | Текст для одного алерту або групи та посилання на Grafana |
| `observability.slack.issue` | Опис проблеми або відновлення для одного алерту |
| `observability.slack.context` | Додаткові дані, зокрема сервер, URL, маршрут або диск |

Якщо всі шаблони є, перейдіть до [налаштування Slack](#3-створіть-застосунок-slack).

### Якщо групи немає або шаблони застаріли

У каталозі встановлення перевірте наявність [вихідного файлу шаблонів](https://github.com/perspectiveteamcom/perspective-victoria-setup/blob/main/config/grafana/alerting/slack-template.yaml) `config/grafana/alerting/slack-template.yaml`. За потреби [оновіть центр](central-update.md). Для вже підключених проєктів виконайте команду нижче. Вона **перегенерує правила всіх активних проєктів і перезапустить центральні `vmagent` та `grafana-server`**. Перед запуском перевірте локальні зміни в `config/projects/*.alerts.yaml`.

```bash
cd /opt/victoria
./observability alerts --active --restart
```

Перевірте, що з’явився `config/grafana-central/provisioning/alerting/observability-slack.yaml`, а у Grafana видно групу. Майстер перезаписує цей файл під час встановлення правил. Не створюйте в інтерфейсі дублікатів [шаблонів із файлу](https://grafana.com/docs/grafana/latest/alerting/set-up/provision-alerting-resources/file-provisioning/). Для власного формату створіть [окрему групу з унікальними іменами](https://grafana.com/docs/grafana/latest/alerting/configure-notifications/template-notifications/manage-notification-templates/) і вкажіть їх у відповідній контактній точці.

## 3. Створіть застосунок Slack

Виберіть канал, наприклад `#ops-alerts`. Переконайтеся, що його учасники можуть бачити назви проєктів, вузлів та адреси перевірок. Для встановлення застосунку може знадобитися погодження адміністратора робочого простору.

1. Відкрийте [Slack Apps](https://api.slack.com/apps) і виберіть **Create New App → Pick features → Continue** (у деяких версіях **From scratch**).
2. Укажіть назву, наприклад `Victoria Alerts`, виберіть потрібний робочий простір і створіть застосунок. Можна також відкрити наявний застосунок моніторингу.
3. Виберіть **один** зі способів підключення нижче. Для фіксованого каналу достатньо вебхука.

### Варіант А. Incoming Webhook

1. У налаштуваннях застосунку відкрийте **Incoming Webhooks** і ввімкніть **Activate Incoming Webhooks**.
2. Натисніть **Add New Webhook to Workspace**, виберіть канал і підтвердьте доступ (**Allow** або **Authorize**). Для приватного каналу спочатку приєднайтеся до нього.
3. У **Webhook URLs for Your Workspace** скопіюйте URL потрібного каналу. Він починається з `https://hooks.slack.com/services/`. [Вебхук Slack](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks/) прив’язаний до вибраного каналу. Для іншого каналу додайте ще один вебхук у тому самому застосунку.

### Варіант Б. Токен бота

1. У **OAuth & Permissions → Scopes → Bot Token Scopes** натисніть **Add an OAuth Scope** і додайте `chat:write`.
2. Виберіть **Install to Workspace → Allow**. Якщо змінили права встановленого застосунку, виконайте **Reinstall to Workspace**. Скопіюйте **Bot User OAuth Token** із префіксом `xoxb-`.
3. У потрібному каналі введіть `/invite` й виберіть бота зі списку. У відомостях про канал скопіюйте **Channel ID**. За такого [набору прав Slack](https://docs.slack.dev/app-management/quickstart-app-settings/) бот може писати в канали, до яких його додали.

**URL вебхука й токен бота є секретами.** Зберігайте їх у менеджері секретів і відповідному полі Grafana. Не додавайте їх у Git, шаблони, комплекти магазинів, повідомлення чи знімки екрана.

## 4. Створіть контактну точку в Grafana

У **Contact points → Add contact point** задайте ім’я `slack-ops` та інтеграцію **Slack**. Якщо точка для цього каналу вже є, відкрийте її через **Edit**. Для кожного наступного каналу створіть окрему точку.

| Спосіб | Webhook URL | Token | Recipient |
| --- | --- | --- | --- |
| Вебхук | Повний URL зі Slack | Залиште порожнім | Залиште порожнім |
| Токен бота | Залиште порожнім | Bot User OAuth Token | Channel ID, наприклад `C0123456789` |

У **Optional Slack settings** відкрийте для кожного поля **Edit → Enter custom message** та вставте відповідний рядок цілком. Якщо доступний вибір **Select notification template**, можна вибрати шаблон за його іменем.

| Поле | Значення |
| --- | --- |
| **Title** | `{{ template "observability.slack.title" . }}` |
| **Text Body** | `{{ template "observability.slack" . }}` |

Крапка перед `}}` передає шаблону всю групу алертів. `issue` та `context` викликаються всередині цих шаблонів. У поля контактної точки вставляйте лише виклики з таблиці. Визначення `{{ define ... }}` вже завантажено з YAML.

Залиште **Disable resolved message** вимкненим, щоб отримувати сповіщення про відновлення. Виберіть **Test → Custom**. Додайте кожну мітку й анотацію окремою парою ключа та значення. Підставте свій тестовий проєкт і середовище.

| Поле | Значення |
| --- | --- |
| **Labels** | `managed_by=observability`, `project=shop-stage`, `environment=staging`, `alert_template=slack-test`, `notification=monitoring`, `severity=warning`, `agent_node=test-01` |
| **Annotations** | `summary=Slack delivery test` |

Натисніть **Send test notification**. У Slack перевірте канал, заголовок **🟠 shop-stage · Slack delivery test** і текст «Server `test-01`». Потім натисніть **Save contact point**. Для невідомого `alert_template` шаблон використовує `summary`, а за його відсутності — `alertname`.

**Test** [перевіряє інтеграцію зі Slack](https://grafana.com/docs/grafana/latest/alerting/configure-notifications/manage-contact-points/integrations/configure-slack/) напряму, оминаючи політики. Стандартний тест без власних міток може показати `Grafana` замість назви проєкту. Посилання на конкретне правило перевірте після налаштування маршруту.

## 5. Налаштуйте політику сповіщень

У **Notification policies → Default policy** виберіть **New child policy**. Якщо вже є маршрут для `managed_by=observability`, відредагуйте його. Стандартні правила комплектів використовують дерево **Default policy**. Окреме іменоване дерево треба явно призначати правилу.

**Спочатку визначте, хто може отримувати алерти.** Наведений маршрут охоплює всі поточні й майбутні проєкти з цією міткою. Для каналу одного магазину відразу додайте в **Matching labels** також `project = shop-stage`, замінивши приклад фактичним значенням з **Alert rules**. Усі умови одного маршруту діють одночасно.

| Поле | Рекомендоване значення | Результат |
| --- | --- | --- |
| **Matching labels** | `managed_by` · `=` · `observability` | Правила, які створює майстер |
| **Contact point** | `slack-ops` | Доставка у вибраний канал |
| **Continue matching siblings** | Вимкнено | Після збігу Grafana не перевіряє наступні політики цього рівня |
| **Override grouping → Group by** | `project`, `environment`, `alert_template` | Додайте три окремі мітки. Два URL однієї HTTPS-перевірки потраплять в одну групу, а різні проєкти й середовища залишаться окремими |
| **Override general timings → Group wait** | `30s` | Час на збір алертів перед першим повідомленням нової групи |
| **Group interval** | `5m` | Як часто Grafana перевіряє зміни групи, включно з відновленням |
| **Repeat interval** | `5d` | Нагадування про активну групу, склад якої не змінювався |

Натисніть **Save policy**. Перевірте [порядок маршрутів](https://grafana.com/docs/grafana/latest/alerting/configure-notifications/create-notification-policy/). Якщо першою спрацює ширша політика з вимкненим **Continue matching siblings**, Grafana пропустить новий маршрут. Залиште одержувача кореневої політики для решти алертів без змін.

### Збої обчислення правил

Для окремого каналу чергових поставте **першою** під **Default policy** політику з умовами `managed_by = observability` і `alert_scope = central`. Виберіть контактну точку чергових, наприклад `slack-ops`, і вимкніть **Continue matching siblings**. Якщо загальний маршрут `managed_by = observability` уже веде до чергових, додаткова політика не потрібна. Перевірте, що канали магазинів мають умову за `project`.

Правило **Observability · Central → Central monitoring check failures** має мітки `notification=central` та `alert_scope=central`. Мітки `project` і `environment` відсутні. Воно перевіряє кожні 30 с, чи поповнювався лічильник помилок обчислення в організації Grafana 1 за останню хвилину. Воно також реагує на невдалий збір метрик Grafana, відсутність свіжого сигналу та помилку самого запиту до **Operations Metrics**.

Якщо умова тримається 5 хвилин, правило переходить із **Pending** у **Firing**. До доставки в Slack додається **Group wait**. Окремий збій може утримувати умову до хвилини після відновлення. Поодинокі помилки повільних правил дивіться в історії Grafana. Правила проєктів під час помилок запиту зберігають стан, тому збій центру не створює для кожного магазину пару повідомлень `DatasourceError` та відновлення. Час спрацювання перевірок самих сервісів не змінюється.

У **Explore → Operations Metrics** перевірте запит `up{job="grafana-alerting"}`. Очікуване значення — `1`. Для діагностики перегляньте `grafana_alerting_rule_evaluation_failures_total{job="grafana-alerting",org="1"}` та журнал `grafana-server`. Якщо весь сервер або Grafana недоступні, для сповіщення про це потрібна зовнішня перевірка.

### Окремі канали для команд

Якщо потрібен загальний канал і окремий для інцидентів, під маршрутом `managed_by=observability` створіть дочірню політику з умовою `notification = incident` і точкою `slack-incidents`. Залиште групування та інтервали успадкованими або задайте коротший **Repeat interval**, наприклад `4h`. Інциденти підуть у `slack-incidents`, решта алертів — у `slack-ops`. Батьківська політика не надсилає додаткову копію, коли спрацювала дочірня.

У [таблиці правил](../project-instance/project-alerts.md#стандартні-правила-проєкту) стовпець «Маршрут» відповідає мітці `notification` (`incident`, `monitoring`, `owner`). Мітка `severity` окремо задає рівень `critical` або `warning`. Для різних магазинів так само можна додати дочірні політики за `project`. Якщо загального каналу немає, створіть окремі маршрути під **Default policy** з обома умовами `managed_by` та `project` для кожного магазину.

## 6. Перевірте доставку й відновлення

Щоб перевірити весь шлях через політику, створіть [тимчасове правило Grafana](https://grafana.com/docs/grafana/latest/alerting/alerting-rules/create-grafana-managed-rule/) у тестовій папці. Воно надішле реальні повідомлення. Попередьте одержувачів і перевірте канал перед збереженням.

1. Відкрийте **Alert rules → New alert rule**, виберіть **Grafana-managed**, задайте ім’я `Slack delivery test` і вкажіть [мітки й анотацію з кроку 4](#4-створіть-контактну-точку-в-grafana).
2. Для запиту **A** виберіть **Operations Metrics**, режим **Code**, тип **Instant** і введіть `vector(time())`. [Функція time()](https://docs.victoriametrics.com/victoriametrics/metricsql/#time) повертає час обчислення в секундах Unix.
3. У Linux виконайте `date -d '+10 minutes' +%s`. Вставте отримане число в умову **Threshold → A → IS BELOW** і позначте її як **Alert condition**. Виберіть або створіть групу обчислення з інтервалом `1m`. Для **Pending period** і **Keep firing for** задайте `0s`. Щойно значення запиту досягне порога, алерт відновиться сам.
4. У **Configure notifications** виберіть **Advanced → Notification policies** і **Default policy**. Натисніть **Preview routing**. Перевірте, що вибрано потрібну точку для `notification=monitoring`. Прямий вибір контактної точки обійде перевірку маршруту.
5. Збережіть правило. Після першого обчислення та **Group wait** перевірте повідомлення в Slack. Відкрийте **Open in Grafana** та звірте адресу й правило.
6. Після заданого часу дочекайтеся стану **Normal** і наступного **Group interval**. Врахуйте інтервал обчислення правила й можливе відставання часу запиту VictoriaMetrics від системного годинника. Очікуваний заголовок — **🟢 shop-stage · Resolved · Slack delivery test**. Видаліть тимчасове правило після перевірки.

## Якщо повідомлення не прийшло або має неправильний вигляд

| Ознака | Що перевірити |
| --- | --- |
| **Test** повертає помилку | Подивіться помилку в **Contact points**. Для вебхука перевірте URL і чи не архівовано канал. Для бота перевірте Channel ID, членство в каналі й право `chat:write`. У разі тайм-ауту перевірте DNS та вихідний HTTPS із `grafana-server` |
| **Test** успішний, але одразу після запуску заголовок і текст порожні | Зачекайте хвилину й повторіть тест. Вбудований Alertmanager [за замовчуванням перевіряє зміни кожні 60 с](https://grafana.com/docs/grafana/latest/setup-grafana/configure-grafana/#alertmanager_config_poll_interval). Якщо повідомлення досі порожнє, пошукайте в журналі `failed to template Slack` і `not defined` |
| **Test** працює, але алерт у **Firing** не надійшов | Звірте мітки конкретного інстансу, дерево **Default policy**, порядок політик, дочірні маршрути, **Silences**, **Mute timings** і **Active timings**. Якщо одержувач `empty`, перевірте, чому Grafana не вибрала маршрут Slack |
| Немає першого повідомлення або повтор прийшов раніше | Алерт, що завершився до кінця **Group wait**, може не надіслати повідомлення. Новий інстанс, відновлення або повторне спрацювання змінюють групу. Звірте **Alert rules → History** та [інтервали групування](https://grafana.com/docs/grafana/latest/alerting/fundamentals/notifications/group-alert-notifications/) |
| Немає повідомлення про відновлення | Перевірте **Disable resolved message**, час `keep_firing_for` у правилі й **Group interval**. Якщо частина групи ще активна, відновлення окремого інстансу видно в тексті групи |
| У повідомленні видно `Value`, `Labels` або помилку шаблону | Перевірте обидва поля **Title** і **Text Body**, крапку у викликах, групу **Observability Slack** та організацію Grafana. Порожні поля вмикають стандартний формат |
| Бракує рядків або посилання | Для групи шаблон показує до чотирьох алертів, спочатку активні, і загальну кількість для більшої групи. Для одного алерту він використовує HTTPS-адресу правила, для групи — адресу Grafana. Перевірте `GRAFANA_ROOT_URL` у новому повідомленні |

Для перевірки журналу підготуйте [повний набір Compose-файлів](shell-manager.md#повний-набір-compose-файлів) і виконайте `docker compose "${compose_args[@]}" logs --since 15m grafana-server`. Перед передаванням журналу вилучіть секрети.

Під час планової заміни вебхука створіть новий для того самого каналу, оновіть контактну точку, перевірте й збережіть її, потім відкличте старий вебхук у Slack. Якщо секрет розкрито, негайно відкличте його й налаштуйте новий.
