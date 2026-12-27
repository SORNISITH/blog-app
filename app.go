package main

import (
	"context"
	_ "embed"
	"errors"
	"log/slog"
	"net/http"
	"time"

	appkit "github.com/SORNISITH/app-kit"
	auditapi "github.com/SORNISITH/audit-api"
	authapi "github.com/SORNISITH/auth-api"
	authperm "github.com/SORNISITH/auth-perm"
	commentapi "github.com/SORNISITH/comment-api"
	fileapi "github.com/SORNISITH/file-api"
	newsletterapi "github.com/SORNISITH/newsletter-api"
	searchapi "github.com/SORNISITH/search-api"
	userapi "github.com/SORNISITH/user-api"
	"github.com/gin-gonic/gin"
)

//go:embed app.config
var settingsFile []byte

// app [Private]: the connected modules.
type app struct {
	*appkit.Kit
	audit    *auditapi.Module
	files    *fileapi.Module
	users    *userapi.Module
	search   *searchapi.Module
	comments *commentapi.Module
	news     *newsletterapi.Module
}

// newApp [Private]: connects every module, settings come from .env.
func newApp() (*app, error) {
	a := &app{}
	var err error
	if a.Kit, err = appkit.New(appkit.Config{
		Name: "My blog", Welcome: "/", OnDelete: a.deleteUserData, Settings: settingsFile,
		Roles: []authperm.Role{{Name: "writer", Description: "Posts of the blog", Permissions: []authperm.Permission{{Object: "blog", Action: "manage"}}}},
		OnLogin: func(c *gin.Context, user authapi.User) {
			a.audit.LogUser(c, user, "login", "", nil)
			// An empty row, so the owner sees every user in the list.
			if err := a.users.Ensure(c.Request.Context(), user.ID); err != nil {
				slog.Error("user details", "error", err)
			}
		},
		// Every change in the routes below is saved.
		BeforeRoutes: func(k *appkit.Kit) error {
			a.audit = auditapi.New(auditapi.Config{Router: k.Router, Auth: k.Auth, DB: k.DB.DB, Dialect: string(k.DB.Dialect), Admin: func(c *gin.Context) { k.Perms.Require("audit", "manage")(c) }})
			k.Router.Use(a.audit.Changes())
			return a.audit.Init()
		},
	}); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := a.connect(ctx); err != nil {
		return nil, errors.Join(err, a.Close(ctx))
	}
	return a, nil
}

// connect [Private]: starts the modules of this app and mounts their routes.
func (a *app) connect(ctx context.Context) error {
	db, dialect := a.DB.DB, string(a.DB.Dialect)
	// Only writers upload.
	uploads := a.Router.Group("", func(c *gin.Context) {
		if c.Request.Method == http.MethodPost {
			a.Perms.Require("blog", "manage")(c)
		}
	})
	files := fileapi.Config{Router: uploads, Auth: a.Auth, DB: db, Dialect: dialect, Store: a.Store, MaxFiles: 100_000, DisableUI: true, Pages: webFS, Keep: appkit.EnvOr("BLOG_CSS", "")}
	if err := a.Settings.Read("file-api", &files, "MaxSize", "MaxFiles"); err != nil {
		return err
	}
	a.files = fileapi.New(files)
	if err := a.files.Init(); err != nil {
		return err
	}
	a.users = userapi.New(userapi.Config{Router: a.Router, Auth: a.Auth, DB: db, Dialect: dialect, Admin: a.Perms.Require("users", "manage")})
	if err := a.users.Init(); err != nil {
		return err
	}
	if err := a.openBlog(ctx); err != nil {
		return err
	}
	if err := a.openTalk(); err != nil {
		return err
	}
	a.Jobs.Every("clean files", 24*time.Hour, func(ctx context.Context) error {
		_, err := a.files.Clean(ctx, 30*24*time.Hour, "SELECT body, image, summary FROM blog_posts", "SELECT photo FROM nz_user_details")
		return err
	})
	a.Jobs.Every("clean audit", 24*time.Hour, func(ctx context.Context) error {
		_, err := a.audit.Clean(ctx, 365*24*time.Hour)
		return err
	})
	return a.Start(a.files)
}

// deleteUserData [Private]: deletes the data of a user before the account is deleted.
func (a *app) deleteUserData(ctx context.Context, user authapi.User) error {
	// The images of the posts belong to the writer.
	if a.Perms.Can(user.ID, "blog", "manage") {
		return authapi.DeleteRefused("Take the writer role away first.")
	}
	return errors.Join(a.users.Delete(ctx, user.ID), a.comments.DeleteUser(ctx, user.ID), a.audit.DeleteUser(ctx, user.ID))
}
