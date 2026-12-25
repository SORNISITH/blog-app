package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	auditapi "github.com/SORNISITH/audit-api"
	authapi "github.com/SORNISITH/auth-api"
	"github.com/SORNISITH/auth-api/database/sqlstore"
	"github.com/SORNISITH/auth-api/notify"
	authperm "github.com/SORNISITH/auth-perm"
	authpermui "github.com/SORNISITH/auth-perm-ui"
	authui "github.com/SORNISITH/auth-ui"
	backupapi "github.com/SORNISITH/backup-api"
	commentapi "github.com/SORNISITH/comment-api"
	dbconnector "github.com/SORNISITH/db-connector"
	errorui "github.com/SORNISITH/error-ui"
	fileapi "github.com/SORNISITH/file-api"
	guardapi "github.com/SORNISITH/guard-api"
	jobapi "github.com/SORNISITH/job-api"
	mailapi "github.com/SORNISITH/mail-api"
	newsletterapi "github.com/SORNISITH/newsletter-api"
	searchapi "github.com/SORNISITH/search-api"
	userapi "github.com/SORNISITH/user-api"
	"github.com/gin-gonic/gin"
)

const maxBody = 8 << 20 // a long Khmer post is big in a form

// app [Private]: the connected modules.
type app struct {
	name     string
	dataDir  string
	url      string
	router   *gin.Engine
	db       *dbconnector.Connector
	auth     *authapi.Module
	perms    *authperm.Module
	audit    *auditapi.Module
	files    *fileapi.Module
	users    *userapi.Module
	mail     *mailapi.Module
	jobs     *jobapi.Module
	search   *searchapi.Module
	comments *commentapi.Module
	news     *newsletterapi.Module
}

// newApp [Private]: reads the settings and connects every module.
func newApp() (*app, error) {
	a := &app{name: envOr("APP_NAME", "My blog"), dataDir: envOr("DATA_DIR", "./data")}
	auth, err := authapi.ConfigFromEnv()
	if err != nil {
		return nil, fmt.Errorf("%w (run: make setup)", err)
	}
	if auth.PublicBaseURL == "" {
		auth.PublicBaseURL = "http://localhost:8080"
	}
	a.url = strings.TrimRight(auth.PublicBaseURL, "/")
	if a.mail, err = newMail(strings.HasPrefix(a.url, "https://")); err != nil {
		return nil, err
	}
	if to := envOr("ALERT_EMAIL", ""); to != "" {
		slog.SetDefault(slog.New(newAlerts(slog.NewTextHandler(os.Stderr, nil), func(text string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			return a.mail.Send(ctx, mailapi.Message{To: to, Subject: a.name + ": error", Text: text})
		})))
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	config := dbconnector.ConfigFromEnv()
	if config.Dialect == dbconnector.SQLite && config.DSN == "" {
		config.DSN = filepath.Join(a.dataDir, "app.db")
	}
	if a.db, err = dbconnector.Open(ctx, config); err != nil {
		return nil, fmt.Errorf("database (run: make services): %w", err)
	}
	if err := a.connect(ctx, auth, config.DSN); err != nil {
		_ = a.db.Close()
		return nil, err
	}
	return a, nil
}

// connect [Private]: starts the modules, creates their tables and mounts the routes.
func (a *app) connect(ctx context.Context, auth authapi.Config, dsn string) error {
	db, dialect := a.db.DB, string(a.db.Dialect)
	if err := a.newRouter(); err != nil {
		return err
	}
	if err := errorui.New(errorui.Config{Router: a.router, Brand: a.name}).Init(); err != nil {
		return err
	}

	auth.Router = a.router
	auth.Database = sqlstore.New(sqlstore.Config{DB: db, Dialect: sqlstore.Dialect(a.db.Dialect)})
	auth.UI = authui.New(authui.Config{Style: authui.Style{Theme: envOr("THEME", "light"), Scale: 1}})
	auth.ResetNotifier, auth.ConfirmNotifier = authMail{a.mail}, authMail{a.mail}
	auth.EnableAccount, auth.EnablePasskeys = true, true
	auth.OnDelete = a.deleteUserData
	auth.OnLogin = func(c *gin.Context, user authapi.User) {
		a.audit.LogUser(c, user, "login", "", nil)
		// An empty row, so the owner sees every user in the list.
		if err := a.users.Ensure(c.Request.Context(), user.ID); err != nil {
			slog.Error("user details", "error", err)
		}
	}
	a.auth = authapi.New(auth)
	a.jobs = jobapi.New(jobapi.Config{DB: db, Dialect: dialect})
	a.perms = authperm.New(authperm.Config{
		Router: a.router, Auth: a.auth, DB: db, Dialect: a.db.Dialect, VerifyUsers: true,
		Roles:       append(authperm.StandardRoles(), authperm.Role{Name: "writer", Description: "Posts of the blog", Permissions: []authperm.Permission{{Object: "blog", Action: "manage"}}}),
		DefaultRole: authperm.RoleUser, Admins: auth.AdminEmails, AdminRole: authperm.RoleRoot,
		UI: authpermui.New(authpermui.Config{Prefix: "/admin/roles", Scale: 1}),
	})
	a.audit = auditapi.New(auditapi.Config{Router: a.router, Auth: a.auth, DB: db, Dialect: dialect, Admin: func(c *gin.Context) { a.perms.Require("audit", "manage")(c) }})
	if err := a.auth.Init(); err != nil {
		return err
	}
	a.auth.Routes.WelcomePage = "/" // the page after sign-in
	if err := a.createAdmin(ctx, auth.AdminEmails); err != nil {
		return err
	}
	// Every change in the routes below is saved.
	a.router.Use(a.audit.Changes())
	if err := a.audit.Init(); err != nil {
		return err
	}
	if err := a.perms.InitContext(ctx); err != nil {
		return err
	}

	store, err := a.storage(ctx)
	if err != nil {
		return err
	}
	// Only writers upload.
	uploads := a.router.Group("", func(c *gin.Context) {
		if c.Request.Method == http.MethodPost {
			a.perms.Require("blog", "manage")(c)
		}
	})
	a.files = fileapi.New(fileapi.Config{Router: uploads, Auth: a.auth, DB: db, Dialect: dialect, Store: store, MaxFiles: 100_000, DisableUI: true})
	if err := a.files.Init(); err != nil {
		return err
	}
	a.users = userapi.New(userapi.Config{Router: a.router, Auth: a.auth, DB: db, Dialect: dialect, Admin: a.perms.Require("users", "manage")})
	if err := a.users.Init(); err != nil {
		return err
	}
	if err := a.openBlog(ctx); err != nil {
		return err
	}
	if err := a.openTalk(); err != nil {
		return err
	}

	if dir := envOr("BACKUP_DIR", ""); dir != "" {
		backup := backupapi.New(backupapi.Config{DB: db, Dialect: dialect, DSN: dsn, Dir: dir})
		if err := backup.Init(); err != nil {
			return err
		}
		a.jobs.Every("backup", 24*time.Hour, backup.Run)
	}
	a.jobs.Every("clean audit", 24*time.Hour, func(ctx context.Context) error {
		_, err := a.audit.Clean(ctx, 365*24*time.Hour)
		return err
	})
	return a.jobs.Init()
}

// storage [Private]: MinIO or S3 with S3_ENDPOINT, else a folder.
func (a *app) storage(ctx context.Context) (fileapi.Store, error) {
	if os.Getenv("S3_ENDPOINT") == "" {
		return fileapi.Disk{Dir: filepath.Join(a.dataDir, "uploads")}, nil
	}
	s3 := fileapi.S3FromEnv()
	if err := s3.Check(); err != nil {
		return nil, err
	}
	if os.Getenv("S3_CREATE_BUCKET") == "true" {
		if err := s3.CreateBucket(ctx); err != nil {
			return nil, fmt.Errorf("storage (run: make services): %w", err)
		}
	}
	return s3, nil
}

// newRouter [Private]: creates the router with logs, limits and the health check.
func (a *app) newRouter() error {
	a.router = gin.New()
	if err := a.router.SetTrustedProxies(envList("TRUSTED_PROXIES")); err != nil {
		return fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}
	a.router.Use(gin.LoggerWithFormatter(func(p gin.LogFormatterParams) string {
		// Without the query, it can hold a secret link.
		return fmt.Sprintf("%s %d %s %s %s\n", p.TimeStamp.Format(time.RFC3339), p.StatusCode, p.Latency, p.Method, p.Request.URL.Path)
	}), gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, err any) {
		slog.Error("panic", "path", c.FullPath(), "error", err, "stack", string(debug.Stack()))
		c.AbortWithStatus(http.StatusInternalServerError)
	}))
	// Phones share one address.
	if err := guardapi.New(guardapi.Config{Router: a.router, PerMinute: 1500, Burst: 500, HTTPS: strings.HasPrefix(a.url, "https://"),
		MaxBody: maxBody, Uploads: []string{"/api/files"}, BlockAfter: 300, OnBlock: func(_ *gin.Context, key string) { slog.Warn("visitor blocked for 10 minutes", "visitor", key) }}).Init(); err != nil {
		return err
	}
	a.router.GET("/healthz", func(c *gin.Context) {
		if err := a.db.Ping(c.Request.Context()); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"ok": false})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	return nil
}

// createAdmin [Private]: creates the first admin account from ADMIN_PASSWORD.
func (a *app) createAdmin(ctx context.Context, admins []string) error {
	password := os.Getenv("ADMIN_PASSWORD")
	if len(admins) == 0 || password == "" {
		return nil
	}
	_, err := a.auth.Database.FindUserByEmail(ctx, strings.ToLower(admins[0]))
	if errors.Is(err, authapi.ErrUserNotFound) {
		_, err = a.auth.AdminCreateUser(ctx, admins[0], "admin", password)
	}
	if err != nil {
		return fmt.Errorf("create the admin account: %w", err)
	}
	return nil
}

// deleteUserData [Private]: deletes the data of a user before the account is deleted.
func (a *app) deleteUserData(ctx context.Context, user authapi.User) error {
	// The images of the posts belong to the writer.
	if a.perms.Can(user.ID, "blog", "manage") {
		return authapi.DeleteRefused("Take the writer role away first.")
	}
	return errors.Join(a.users.Delete(ctx, user.ID), a.comments.DeleteUser(ctx, user.ID), a.audit.DeleteUser(ctx, user.ID))
}

// close [Private]: waits for open work and closes the database.
func (a *app) close(ctx context.Context) error {
	return errors.Join(a.jobs.Close(ctx), a.auth.Close(ctx), a.db.Close())
}

// newMail [Private]: creates the email sender; without SMTP_HOST emails only go to the log.
func newMail(public bool) (*mailapi.Module, error) {
	config := mailapi.ConfigFromEnv()
	if config.Host == "" {
		if public {
			return nil, errors.New("SMTP_HOST is required for a public https address: sign-up sends a confirm link")
		}
		config.Sender = mailapi.LogSender{}
	}
	mail := mailapi.New(config)
	return mail, mail.Init()
}

// authMail [Private]: sends the emails of auth-api.
type authMail struct{ mail *mailapi.Module }

// SendPasswordReset [Public]: sends the reset link.
func (m authMail) SendPasswordReset(ctx context.Context, msg authapi.PasswordResetMessage) error {
	return m.mail.Send(ctx, mailapi.Message{To: msg.Email, Subject: "Reset your password", Text: notify.ResetText(msg)})
}

// SendEmailConfirm [Public]: sends the confirm link.
func (m authMail) SendEmailConfirm(ctx context.Context, msg authapi.EmailConfirmMessage) error {
	return m.mail.Send(ctx, mailapi.Message{To: msg.Email, Subject: "Confirm your email", Text: notify.ConfirmText(msg)})
}
