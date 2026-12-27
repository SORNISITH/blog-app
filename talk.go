package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	authapi "github.com/SORNISITH/auth-api"
	commentapi "github.com/SORNISITH/comment-api"
	mailapi "github.com/SORNISITH/mail-api"
	newsletterapi "github.com/SORNISITH/newsletter-api"
	"github.com/gin-gonic/gin"
)

// topic [Private]: returns the name of the comments of a post.
func topic(postID string) string { return "post:" + postID }

// openTalk [Private]: starts the comments and the newsletter.
func (a *app) openTalk() error {
	db, dialect := a.DB.DB, string(a.DB.Dialect)
	comments := commentapi.Config{
		Router: a.Router, Auth: a.Auth, DB: db, Dialect: dialect,
		Check: func(ctx context.Context, _ authapi.User, c *commentapi.Comment) error {
			post, err := a.one(ctx, "id", strings.TrimPrefix(c.Topic, "post:"))
			if err != nil || !post.Published() || c.Topic != topic(post.ID) {
				return errors.New("this post has no comments")
			}
			return nil
		},
	}
	news := newsletterapi.Config{
		Router: a.Router, DB: db, Dialect: dialect, URL: a.URL, Brand: a.Name,
		Send: func(ctx context.Context, to, subject, text string) error {
			return a.Mail.Send(ctx, mailapi.Message{To: to, Subject: subject, Text: text})
		},
	}
	if err := errors.Join(
		a.Settings.Read("comment-api", &comments, "Open", "MaxLength", "MaxPerHour"),
		a.Settings.Read("newsletter-api", &news, "Brand", "ConfirmText"),
	); err != nil {
		return err
	}
	a.comments, a.news = commentapi.New(comments), newsletterapi.New(news)
	if err := errors.Join(a.comments.Init(), a.news.Init()); err != nil {
		return err
	}
	a.Jobs.Handle("news", a.newsJob)
	a.Jobs.Every("clean newsletter", 24*time.Hour, func(ctx context.Context) error {
		_, err := a.news.Clean(ctx)
		return err
	})
	admin := a.Router.Group("/admin/comments", a.Auth.RequireAuth(), a.Perms.Require("blog", "manage"))
	admin.GET("", a.adminComments)
	admin.POST("/:id", a.checkComment)
	return nil
}

// newsJob [Private]: sends a post to the newsletter, after an error it continues with the others.
func (a *app) newsJob(ctx context.Context, data []byte) error {
	var id string
	if err := json.Unmarshal(data, &id); err != nil {
		return err
	}
	post, err := a.one(ctx, "id", id)
	if errors.Is(err, errPost) || err == nil && !post.Published() {
		return nil
	}
	if err != nil {
		return err
	}
	short, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	sent, err := a.news.Post(short, post.ID, post.Title, strings.TrimSpace(post.Title+"\n\n"+post.Summary)+"\n\n"+a.URL+"/p/"+post.Slug)
	if err != nil && sent > 0 {
		// A long list needs more than one job, and only a job without progress counts as a try.
		return a.Jobs.Add(ctx, "news", post.ID)
	}
	return err
}

// sendNews [Route]: POST /admin/posts/:id/news
func (a *app) sendNews(c *gin.Context) {
	post, err := a.one(c.Request.Context(), "id", c.Param("id"))
	if err == nil && !post.Published() {
		err = errPost
	}
	if err == nil {
		err = a.Jobs.Add(c.Request.Context(), "news", post.ID)
	}
	if err != nil {
		a.fail(c, err)
		return
	}
	a.show(c, http.StatusOK, "message.html", gin.H{"Title": "The emails are on their way. Nobody gets the same post twice."})
}

// adminComments [Route]: GET /admin/comments
func (a *app) adminComments(c *gin.Context) {
	waiting, err := a.comments.Waiting(c.Request.Context())
	if err != nil {
		a.fail(c, err)
		return
	}
	a.show(c, http.StatusOK, "comments.html", gin.H{"Title": "Comments to check", "Comments": waiting})
}

// checkComment [Route]: POST /admin/comments/:id
func (a *app) checkComment(c *gin.Context) {
	var err error
	if c.PostForm("do") == "delete" {
		err = a.comments.Delete(c.Request.Context(), c.Param("id"), "")
	} else {
		_, err = a.comments.Change(c.Request.Context(), c.Param("id"), true, c.PostForm("reply"))
	}
	if err != nil && !errors.Is(err, commentapi.ErrNotFound) {
		a.fail(c, err)
		return
	}
	c.Redirect(http.StatusSeeOther, "/admin/comments")
}
