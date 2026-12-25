<p align="center"><img src="web/static/icon.svg" width="72" alt="Elbow logo"></p>
<h1 align="center">Elbow: Poke alternative in Go</h1>
<p align="center">A self-hosted assistant that watches things for you and writes one short message when it matters.<br>Full source code: message thread, watchers, calm rules, Telegram, team recipes, billing, support desk and admin.</p>

<p align="center"><img src="docs/screenshots/thread.jpg" width="860" alt="The thread with a price message, a ticket message and today's limit"></p>

## What it does

**It watches**

- **Web pages**: the lines that changed, with before and after. Choose a part such as `#price`, words that must appear and lines to ignore
- **Numbers and values** in JSON answers, with conditions such as below 900 or moves by 10 percent. A condition is told once, and again only after it was false in between
- **Feeds** in RSS and Atom, filtered by your words
- **Your own systems**: a private address that takes requests from scripts, forms and services
- **Dates**, once or every day, weekday, week, month or year

**It stays calm**

- Quiet hours by the clock on your wall, also across midnight and when clocks change. In the morning you get one message, not twelve
- A daily limit for you and one for each watcher. Everything above it goes into one daily summary
- Counters, clocks and rotating texts are recognised and ignored. You see the list and can take a place back
- One message per change, also after a restart

**It listens**

- Buttons under each message: **Remind me tonight**, **Less of this** and **Stop**. They change the watcher, and Elbow says what it changed
- Plain sentences: `Remind me tomorrow at 9 to call Anna`, `Watch https://… for tickets`, `Quiet until 14:00`, `Why?`
- A log that explains why something was sent, held back or left out

**It reaches you**

- One thread on the web that you can add to the home screen of a phone
- Your own Telegram bot, with buttons and sentences. Only the one chat that you link is heard
- Signed web requests to an address of your choice

**It is a polite visitor**

- An honest name in each request, no contact details of yours
- `robots.txt` is followed for web pages, conditional requests save traffic, one address is asked at most once in five minutes, however many watchers use it
- Longer pauses after errors, and `Retry-After` is respected

**It shares without leaking**

- Turn a watcher into a recipe for your team. Keys are never part of it, and private parts of the address are removed
- Shared word lists, used as `@name` in any watcher
- Watchers, messages and the log are private to each person, also towards the workspace owner

**Without a language model** all of this works. Comparing, conditions, limits, summaries, sentences and reminders are plain rules.

## Screenshots

| A watcher | The log |
| --- | --- |
| ![Watcher with what it remembers and ignores](docs/screenshots/watcher.jpg) | ![Why it spoke or stayed quiet](docs/screenshots/why.jpg) |

| Channels | A recipe |
| --- | --- |
| ![Telegram and web requests](docs/screenshots/channels.jpg) | ![A shared recipe](docs/screenshots/recipe.jpg) |

| Public site | On the phone |
| --- | --- |
| ![Home page](docs/screenshots/home.jpg) | <img src="docs/screenshots/phone.jpg" width="230" alt="The thread on a phone"> |

The demo workspace uses invented places. Their addresses end in `.example` and do not exist.

## Connect Telegram

1. Create a bot with @BotFather and copy its token.
2. Open **Channels**, paste the token and choose **Connect bot**.
3. Send the shown `/start` line to your bot. The first private chat with the right code is linked.

With an https `BASE_URL`, Telegram sends updates to your server and proves itself with a secret. Without one, the server asks Telegram every few seconds, so it also works at home.

## API example

```bash
# from any script, with the private address of a watcher
curl -X POST http://127.0.0.1:8080/hook/YOUR_ADDRESS \
  -d '{"title": "Backup failed", "text": "Disk 2 is full"}'

# create a watcher
curl -X POST http://127.0.0.1:8080/api/v1/watchers \
  -H "Authorization: Bearer $API_KEY" \
  -d '{"kind": "json", "name": "Euro", "url": "https://rates.example.com/latest",
       "path": "rates.USD", "op": "above", "want": "1.15",
       "reason": "Then I buy the machine", "every": 360}'
```

The page `/docs` in the app describes the thread, the buttons, the log and how to check a signature.

## Business features in every workspace

| Area | What is included |
| --- | --- |
| Public site | Home, features, pricing, about, FAQ, blog, contact, status, API docs, terms, privacy, sitemap |
| Accounts | Sign-up, sign-in, password reset, device list, rate limits |
| Teams | Several workspaces per user, email invitations, seat limits |
| Billing | Plans with enforced limits, invoices, manual payment approval, Stripe Checkout with signed webhooks |
| Support | Ticket threads between customers and staff |
| API | REST API, scoped keys (read-only or read and write), 120 requests a minute per key |
| Data | Search, filters and CSV export for recipes and word lists |
| Administration | Users, workspaces, invoices, support desk, messages, blog, email log, audit log, settings |
| Live updates | Notifications over server-sent events |

## Roles

| Role | Access |
| --- | --- |
| Owner | Everything in the workspace, including plan and payments |
| Manager | Team, API keys, model connection, activity log, all modules |
| Editor | Own watchers and channels, shared recipes and word lists |
| Viewer | Own thread, sentences, reminders and calm rules; read and export recipes and word lists |
| Support (platform) | Users and workspaces (read), tickets, contact messages |
| Administrator (platform) | The whole installation |

## Quick start

You need Go 1.27 or newer, or Docker.

```bash
git clone https://github.com/imranbru99/poke-ai-alternative-source-code.git
cd poke-ai-alternative-source-code
go run . -demo
```

Open http://127.0.0.1:8080 and sign in with `owner@demo.test` and `demo-pass-2026`. The same password works for `admin@`, `support@`, `manager@`, `editor@` and `viewer@demo.test`. The `-demo` flag is for local testing only.

### Production

```bash
cp .env.example .env
# set BASE_URL, ADMIN_EMAIL and ADMIN_PASSWORD in .env
docker compose up -d --build
```

Put a reverse proxy with HTTPS in front of port 8080 and set `TRUST_PROXY=true` in `.env`, so that limits count each visitor and not the proxy. The proxy has to add the visitor's address to `X-Forwarded-For`, and port 8080 should be reachable only through it. Back up the `data` volume: it holds the database and the encryption key.

## Connecting a language model

A model is optional and has two small jobs: it writes the message in friendlier words, and it rates from 1 to 5 how useful it is for your reason. A message rated 1 or 2 waits for the daily summary. The model gets your reason, the name of the watcher and the changed text. It cannot start, stop or send anything, links in its answer are removed, and the facts are always shown below its words. When it fails, Elbow uses plain words. Each person can switch it off under **Calm rules**. Any endpoint in the OpenAI format works, hosted or on your own computer.

Set it for the whole server with `LLM_BASE_URL`, `LLM_API_KEY` and `LLM_MODEL`, or per workspace under **Settings**. Keys are stored encrypted with AES-GCM.

To let workspaces use a model on a private address, set `ALLOW_PRIVATE_NETWORK=true`. It is off by default so that users cannot reach your internal network.

## Technology

- Go with the standard library HTTP server, router and templates
- SQLite in WAL mode through a pure Go driver, so there is no CGO and no separate database
- Server-rendered pages with a small amount of plain JavaScript, no front-end build step
- One binary with every template and asset embedded
- PBKDF2 password hashing, cross-origin request protection, content security policy, private-address blocking for outgoing requests

```
main.go              start-up and shutdown
internal/platform    accounts, roles, billing, support, administration, module engine
internal/agent       model client and network safety
internal/look        comparing pages, feeds and values, robots.txt
internal/app         watchers, calm rules, thread, channels, polite web client
web                  templates, styles, scripts
```

Run the checks with `go vet ./... && go test ./...`.

## Known limits

- Pages that are built by scripts in the browser have no text to compare. Elbow does not run a browser and says so on the watcher.
- Pages behind a sign-in form cannot be watched. One fixed header, such as an API key, is possible.
- There are no push messages to a locked phone from the web app itself. Use Telegram or a web request channel for that.
- A change that comes and goes between two looks is not seen. The first look and the second one a few minutes later only learn, so a change between those two is ignored.
- When the server stops while a Telegram message is on its way, the message is not sent again, because nobody can tell whether it arrived. It is always in the thread. Web requests are repeated with the same number.
- Telegram was tested with a local stand-in for its API, not with a real bot.
- Whoever runs the server can read the database, including threads.
- One server process per database. SQLite suits small and medium teams, not multi-server clusters.
- Paid plans last one month and are renewed by a new payment. There is no automatic card renewal.
- The Docker files are provided as a starting point and were not run in the release checks.
- Stripe and email need your own accounts and keys. Test them with your credentials before launch.
- The terms and privacy pages are templates and need legal review.

## License

[MIT](LICENSE)

## Notice

Elbow is an independent project with its own code. It is not affiliated with, endorsed by or connected to the makers of Poke, or to Telegram. "Poke" is named only to describe what this project is an alternative to.

## Contact

Built and maintained by **Imran Ahmed**. For custom development, installation, integrations or a tailored version of this project:

- Contact: https://imrandev.bd/contact
- Website: https://imrandev.bd
- GitHub: https://github.com/imranbru99
