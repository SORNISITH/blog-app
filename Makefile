COMPOSE := docker compose
FILE ?= $(lastword $(sort $(wildcard backups/*.sql.gz)))

.DEFAULT_GOAL := help
.PHONY: help setup services run seed test stop psql backup restore deploy logs

help: ## show the commands
	@grep -E '^[a-z]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  make %-10s %s\n", $$1, $$2}'

.env:
	@session=$$(openssl rand -hex 32) admin=$$(openssl rand -hex 8) db=$$(openssl rand -hex 24) s3=$$(openssl rand -hex 24); umask 077; \
	sed "s#@SESSION_KEY@#$$session#; s#@ADMIN_PASSWORD@#$$admin#; s#@S3_SECRET_KEY@#$$s3#; s#@DB_PASSWORD@#$$db#" .env.example > .env
	@echo "made .env with new passwords: change APP_NAME and ADMIN_EMAILS there"

setup: .env ## make .env with new passwords

services: .env ## start PostgreSQL and MinIO
	@$(COMPOSE) up -d --wait db storage

run: services ## start the blog on http://localhost:8080
	go run .

seed: services ## add example posts to an empty blog
	go run . seed

test: ## check the code
	go vet ./... && go test ./...

stop: ## stop everything, the data stays
	$(COMPOSE) --profile online stop

psql: services ## open the database
	$(COMPOSE) exec db psql -U blog blog

backup: services ## save the database in backups/
	@umask 077; mkdir -p backups; file=backups/blog-$$(date -u +%Y%m%d-%H%M%S).sql; \
	$(COMPOSE) exec -T db pg_dump -U blog --no-owner blog > $$file.part && mv $$file.part $$file && gzip $$file && echo "$$file.gz"

restore: services ## replace the database with a backup: FILE=backups/x.sql.gz SURE=yes
	@[ -f "$(FILE)" ] && [ "$(SURE)" = yes ] || { echo "this deletes the database of now. usage: make restore FILE=$(FILE) SURE=yes"; exit 1; }
	@gzip -t "$(FILE)"
	@$(COMPOSE) --profile online stop app
	@$(COMPOSE) exec -T db dropdb -U blog --if-exists blog_new
	@$(COMPOSE) exec -T db createdb -U blog blog_new
	@gunzip -c "$(FILE)" | $(COMPOSE) exec -T db psql -U blog -q -v ON_ERROR_STOP=1 blog_new >/dev/null
	@$(COMPOSE) exec -T db dropdb -U blog --force blog
	@$(COMPOSE) exec -T db psql -U blog -q -d postgres -c "ALTER DATABASE blog_new RENAME TO blog"
	@echo "restored $(FILE), start the blog again"

deploy: .env ## build and start the blog online with https
	@grep -qE '^DOMAIN=.+' .env && grep -qE '^SMTP_HOST=.+' .env && ! grep -q '^ADMIN_EMAILS=owner@example.com' .env || { echo "set DOMAIN, SMTP_HOST and ADMIN_EMAILS in .env first"; exit 1; }
	go mod vendor
	$(COMPOSE) --profile online up -d --build --wait

logs: ## show the log of the online blog
	$(COMPOSE) logs -f app
