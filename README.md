# blog-app: A complete blog in one folder

Start a new blog with one command. Posts in Markdown, images, tags, search, RSS, comments, newsletter, login and backups are connected in one Go program. Your own changes go in `blog.go` and `web/`.

## Configuration

```bash
git clone https://github.com/SORNISITH/blog-app my-blog && cd my-blog
grep -v '^replace ' go.mod > go.tmp && mv go.tmp go.mod && go mod tidy # download the modules
make run  # http://localhost:8080
make seed # in a second terminal: example posts
```

- Needs Go, Docker and `make`.
- `make run` starts PostgreSQL and MinIO, and makes `.env` with new passwords when it is missing.
- Owner login: `ADMIN_EMAILS` and `ADMIN_PASSWORD` in `.env`, then **Write**.

### Change a setting

- `app.config`, or http://localhost:8080/settings-dev: titles, limits and more, then start the app again.
- `make settings`: shows every setting for `app.config`, its value now and what it does.
- Another value online: `{"online": {"file-api": {"MaxFiles": 500}}}` in `app.config`.
- `make check`: says what is wrong in `app.config` and missing in `.env` before you go online.

### Config

| Variable | Purpose | Default |
| --- | --- | --- |
| `APP_NAME` / `BLOG_ABOUT` | name / one sentence on the first page | `My blog` |
| `TZ` | time of your country, for dates in emails and on invoices | `Asia/Phnom_Penh` |
| `ADMIN_EMAILS` / `ADMIN_PASSWORD` | owner account, change it before the first start | `owner@example.com` / random |
| `BLOG_LANG` | language of the posts | `en` |
| `BLOG_THEME` / `BLOG_CSS` | `auto` `light` `dark` / `:root{--primary:#a30}` | `auto` / none |
| `DATABASE_URL` | PostgreSQL; empty = SQLite in `DATA_DIR` | made by `make setup` |
| `S3_*` | MinIO, Amazon S3 or Cloudflare R2; empty `S3_ENDPOINT` = folder in `DATA_DIR` | made by `make setup` |
| `SMTP_*` | email server | log only; required online |
| `ALERT_EMAIL` | gets app errors | off |
| `PHONE_LOGIN` / `HUMAN_CHECK` | `true` = login by phone number, free with `TELEGRAM_BOT_TOKEN` / task for the browser before sign-up | off / on when online |
| `WHATSAPP_*` `TELEGRAM_GATEWAY_TOKEN` | paid codes for the phone login | off |
| `GOOGLE_*` `TELEGRAM_*` | login buttons | off |
| `DOMAIN` | your domain | required online |

## Custom

| File | Change |
| --- | --- |
| `web/*.html` `web/blog.css` | pages and colors |
| `blog.go` | posts, search, feed |
| `talk.go` | comments, newsletter |
| `app.go` | modules and their settings |

Give a helper the role `writer` on `/admin/roles`: posts and images, not users.

## Commands

| Command | Does |
| --- | --- |
| `make run` | starts everything |
| `make dev` | like `make run`, and starts again after every change, also in the modules |
| `make seed` | example posts, only in an empty blog |
| `make test` | checks the code |
| `make stop` | stops everything, the data stays |
| `make psql` | opens the database |
| `make backup` | saves the database in `backups/` |
| `make restore FILE= SURE=yes` | replaces the database with a backup |
| `make deploy` / `make logs` | online with HTTPS / its log |

## Endpoints

| Method | Path | Returns |
| --- | --- | --- |
| `GET` | `/` `/?tag=` `/?q=` `/?page=` | posts |
| `GET` | `/p/:slug` | one post |
| `GET` | `/rss.xml` `/sitemap.xml` `/robots.txt` | feed and search engines |
| `GET` `POST` | `/admin/posts` `/admin/posts/:id` | write posts, role `writer` |
| `GET` `POST` | `/admin/comments` | comments to check, role `writer` |
| `*` | `/api/comments` `/api/newsletter` | see the modules |
| `GET` | `/login` `/register` `/account` `/admin/roles` | accounts and roles |
| `GET` `PUT` | `/api/users/me` | details of the user: name, phone, photo; own fields in `app.go` |
| `GET` | `/api/users` | all users, owner only |
| `GET` | `/healthz` | `200`, or `503` when the database is down |

## Limits

- Without the other modules next to this folder: `sed -i '/=> \.\.\//d' go.mod && go mod tidy`, then Go downloads the released versions.
- HTML inside a post is not shown.
- `make backup` saves the database. The daily backup also saves the images, the newest 7 days stay.
- Copy in another place: set `BACKUP_S3_*` and `BACKUP_PASSWORD` in `.env`. Read a copy: `openssl enc -d -aes-256-cbc -pbkdf2 -pass env:BACKUP_PASSWORD -in x.sql.gz.enc -out backups/x.sql.gz`, then `make restore`.
- A new address of a post breaks old links to it.
- Images that no post uses are deleted after 30 days.
- Comments are visible after a writer has checked them.
- One server.
- MinIO has the license AGPL-3.0; it runs as its own program and is not changed.

## License

| Use | Allowed |
| --- | --- |
| Learning, testing, private projects, schools, charities | yes: [PolyForm Noncommercial 1.0.0](LICENSE) |
| Selling it, or using it for a business | only with a paid license: open an issue at <https://github.com/SORNISITH/blog-app/issues> |

- The modules from `github.com/SORNISITH` in `go.mod` keep their own license.
