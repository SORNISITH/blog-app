package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/xml"
	"errors"
	"fmt"
	appkit "github.com/SORNISITH/app-kit"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	searchapi "github.com/SORNISITH/search-api"
	"github.com/gin-gonic/gin"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

const (
	pageSize = 10
	columns  = "id, slug, title, summary, body, image, tags, published_at, updated_at"
)

//go:embed web
var webFS embed.FS

var (
	pages = template.Must(template.New("").Funcs(template.FuncMap{
		"date":  func(t time.Time) string { return t.Format("2 January 2006") },
		"small": smallImage,
	}).ParseFS(webFS, "web/*.html"))
	// Raw HTML in a post is not shown, so a writer cannot add scripts.
	markdown = goldmark.New(goldmark.WithExtensions(extension.GFM))
	badSlug  = regexp.MustCompile(`-{2,}`)
	errPost  = errors.New("post not found")
)

// Post [Public]: one post of the blog.
type Post struct {
	ID, Slug, Title, Summary, Body, Image string
	Tags                                  []string
	PublishedAt                           time.Time // zero: draft
	UpdatedAt                             time.Time
}

// Published [Public]: reports whether everyone can read the post.
func (p Post) Published() bool { return !p.PublishedAt.IsZero() }

// TagText [Public]: returns the tags for the form.
func (p Post) TagText() string { return strings.Join(p.Tags, ", ") }

// Filter [Public]: which posts to list.
type Filter struct {
	Tag    string
	Drafts bool // true -> also drafts
	Page   int  // 1 is the first page
}

// openBlog [Private]: creates the table and mounts the pages.
func (a *app) openBlog(ctx context.Context) error {
	if _, err := a.DB.DB.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS blog_posts (id VARCHAR(40) PRIMARY KEY, slug VARCHAR(191) NOT NULL UNIQUE, title VARCHAR(200) NOT NULL, summary VARCHAR(500) NOT NULL, body TEXT NOT NULL, image VARCHAR(1000) NOT NULL, tags VARCHAR(500) NOT NULL, published_at BIGINT NOT NULL, updated_at BIGINT NOT NULL)"); err != nil {
		return fmt.Errorf("create blog_posts: %w", err)
	}
	a.search = searchapi.New(searchapi.Config{DB: a.DB.DB, Dialect: string(a.DB.Dialect), Table: "blog_posts", Title: "title", Fields: []string{"summary", "body"}, Where: "published_at > 0"})
	if err := a.search.InitContext(ctx); err != nil {
		return err
	}
	a.Router.GET("/", a.home)
	a.Router.GET("/p/:slug", a.read)
	a.Router.GET("/rss.xml", a.rss)
	a.Router.GET("/sitemap.xml", a.sitemap)
	a.Router.GET("/robots.txt", func(c *gin.Context) {
		c.String(http.StatusOK, "User-agent: *\nDisallow: /admin/\nSitemap: %s/sitemap.xml\n", a.URL)
	})
	for _, name := range []string{"blog.css", "edit.js", "talk.js"} {
		a.Router.GET("/web/"+name, func(c *gin.Context) {
			c.Header("Cache-Control", "no-cache")
			c.FileFromFS("web/"+name, http.FS(webFS))
		})
	}
	admin := a.Router.Group("/admin/posts", a.Auth.RequireAuth(), a.Perms.Require("blog", "manage"))
	admin.GET("", a.adminPosts)
	admin.GET("/:id", a.editPost)
	admin.POST("/:id", a.savePost)
	admin.POST("/:id/delete", a.deletePost)
	admin.POST("/:id/news", a.sendNews)
	return nil
}

// sql [Private]: changes ? to the placeholders of PostgreSQL.
func (a *app) sql(query string) string {
	if string(a.DB.Dialect) != "postgres" {
		return query
	}
	for n := 1; strings.Contains(query, "?"); n++ {
		query = strings.Replace(query, "?", "$"+strconv.Itoa(n), 1)
	}
	return query
}

// posts [Private]: reads posts with a WHERE text from this file.
func (a *app) posts(ctx context.Context, where string, args ...any) ([]Post, error) {
	rows, err := a.DB.DB.QueryContext(ctx, a.sql("SELECT "+columns+" FROM blog_posts "+where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []Post{}
	for rows.Next() {
		var p Post
		var tags string
		var published, updated int64
		if err := rows.Scan(&p.ID, &p.Slug, &p.Title, &p.Summary, &p.Body, &p.Image, &tags, &published, &updated); err != nil {
			return nil, err
		}
		p.Tags = strings.FieldsFunc(tags, func(r rune) bool { return r == ',' })
		p.UpdatedAt = time.UnixMilli(updated)
		if published > 0 {
			p.PublishedAt = time.UnixMilli(published)
		}
		all = append(all, p)
	}
	return all, rows.Err()
}

// list [Private]: returns a page of posts, newest first, and whether there are more.
func (a *app) list(ctx context.Context, f Filter) ([]Post, bool, error) {
	where, args := "WHERE published_at > 0", []any{}
	if f.Drafts {
		where = "WHERE 1 = 1"
	}
	if f.Tag != "" {
		// Tags are saved as ,go,web, and hold no signs with a meaning in LIKE.
		where += " AND tags LIKE ?"
		args = append(args, "%,"+slugify(f.Tag)+",%")
	}
	order := " ORDER BY published_at DESC, id"
	if f.Drafts {
		order = " ORDER BY CASE WHEN published_at = 0 THEN 0 ELSE 1 END, published_at DESC, updated_at DESC, id"
	}
	f.Page = max(1, min(f.Page, 10_000))
	all, err := a.posts(ctx, fmt.Sprintf("%s%s LIMIT %d OFFSET %d", where, order, pageSize+1, (f.Page-1)*pageSize), args...)
	if err != nil || len(all) <= pageSize {
		return all, false, err
	}
	return all[:pageSize], true, nil
}

// find [Private]: returns the published posts that fit the words, best first.
func (a *app) find(ctx context.Context, text string) ([]Post, error) {
	ids, err := a.search.Search(ctx, text, 50)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	found, err := a.posts(ctx, "WHERE id IN (?"+strings.Repeat(", ?", len(ids)-1)+")", args...)
	slices.SortFunc(found, func(x, y Post) int { return slices.Index(ids, x.ID) - slices.Index(ids, y.ID) })
	return found, err
}

// one [Private]: returns one post by slug or id.
func (a *app) one(ctx context.Context, column, value string) (Post, error) {
	found, err := a.posts(ctx, "WHERE "+column+" = ?", value)
	if err == nil && len(found) == 0 {
		err = errPost
	}
	if err != nil {
		return Post{}, err
	}
	return found[0], nil
}

// save [Private]: checks and saves a post, a new one without ID; publish makes it public.
func (a *app) save(ctx context.Context, p Post, publish bool) (Post, error) {
	for _, field := range []struct {
		name string
		text *string
		most int
	}{{"title", &p.Title, 200}, {"summary", &p.Summary, 500}, {"text", &p.Body, 500_000}, {"image", &p.Image, 1000}} {
		*field.text = strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(*field.text, ""), "\x00", ""))
		if len([]rune(*field.text)) > field.most {
			return p, badPost(fmt.Sprintf("The %s is too long, %d letters at most.", field.name, field.most))
		}
	}
	if p.Title == "" {
		return p, badPost("Write a title.")
	}
	if p.Slug = slugify(p.Slug); p.Slug == "" {
		p.Slug = slugify(p.Title)
	}
	if p.Slug == "" {
		p.Slug = strings.ToLower(rand.Text()[:10])
	}
	tags := []string{}
	for _, tag := range p.Tags {
		if tag = slugify(tag); tag != "" && !slices.Contains(tags, tag) {
			tags = append(tags, tag)
		}
	}
	p.Tags = tags
	saved := ""
	if len(tags) > 0 {
		saved = "," + strings.Join(tags, ",") + ","
	}
	if len([]rune(saved)) > 500 {
		return p, badPost("Too many tags.")
	}
	if other, err := a.one(ctx, "slug", p.Slug); err == nil && other.ID != p.ID {
		return p, badPost("Another post has this address, change it.")
	} else if err != nil && !errors.Is(err, errPost) {
		return p, err
	}
	now := time.Now()
	p.UpdatedAt = now
	published := int64(0)
	if publish {
		if !p.Published() {
			p.PublishedAt = now
		}
		published = p.PublishedAt.UnixMilli()
	} else {
		p.PublishedAt = time.Time{}
	}
	if p.ID == "" {
		p.ID = strings.ToLower(rand.Text())
		_, err := a.DB.DB.ExecContext(ctx, a.sql("INSERT INTO blog_posts ("+columns+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)"), p.ID, p.Slug, p.Title, p.Summary, p.Body, p.Image, saved, published, now.UnixMilli())
		return p, err
	}
	_, err := a.DB.DB.ExecContext(ctx, a.sql("UPDATE blog_posts SET slug = ?, title = ?, summary = ?, body = ?, image = ?, tags = ?, published_at = ?, updated_at = ? WHERE id = ?"), p.Slug, p.Title, p.Summary, p.Body, p.Image, saved, published, now.UnixMilli(), p.ID)
	return p, err
}

// badPost [Private]: a message for the writer.
type badPost string

// Error [Public]: returns the message.
func (e badPost) Error() string { return string(e) }

// slugify [Private]: makes a text ready for a link, Khmer letters stay.
func slugify(text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return '-'
	}, text)
	letters := []rune(strings.Trim(badSlug.ReplaceAllString(text, "-"), "-"))
	return strings.Trim(string(letters[:min(len(letters), 100)]), "-")
}

// smallImage [Private]: returns the link of a small image from file-api.
func smallImage(link string) string {
	if strings.HasPrefix(link, "/api/files/") && !strings.Contains(link, "?") {
		return link + "?w=800"
	}
	return link
}

// show [Private]: writes a page with the values that every page needs.
func (a *app) show(c *gin.Context, status int, name string, view gin.H) {
	user, ok := a.Auth.CurrentUser(c)
	view["Blog"], view["About"], view["URL"] = a.Name, appkit.EnvOr("BLOG_ABOUT", ""), a.URL
	view["Lang"], view["Theme"], view["CSS"] = appkit.EnvOr("BLOG_LANG", "en"), appkit.EnvOr("BLOG_THEME", "auto"), template.CSS(appkit.EnvOr("BLOG_CSS", ""))
	view["User"], view["Writer"] = ok, ok && a.Perms.Can(user.ID, "blog", "manage")
	var page bytes.Buffer
	if err := pages.ExecuteTemplate(&page, name, view); err != nil {
		a.fail(c, err)
		return
	}
	// The top of the page is different after sign-in.
	c.Header("Cache-Control", "private, no-cache")
	c.Data(status, "text/html; charset=utf-8", page.Bytes())
}

// fail [Private]: answers with an error page.
func (a *app) fail(c *gin.Context, err error) {
	if errors.Is(err, errPost) || errors.Is(err, sql.ErrNoRows) {
		a.show(c, http.StatusNotFound, "message.html", gin.H{"Title": "Post not found"})
		return
	}
	slog.Error("blog", "path", c.FullPath(), "error", err)
	c.String(http.StatusInternalServerError, "Something went wrong, try again.")
}

// home [Route]: GET /
func (a *app) home(c *gin.Context) {
	ctx, query := c.Request.Context(), strings.TrimSpace(c.Query("q"))
	view := gin.H{"Query": query, "Tag": c.Query("tag")}
	if query != "" {
		found, err := a.find(ctx, query)
		if err != nil {
			a.fail(c, err)
			return
		}
		view["Posts"], view["Title"] = found, "Search: "+query
		a.show(c, http.StatusOK, "home.html", view)
		return
	}
	page, _ := strconv.Atoi(c.Query("page"))
	page = max(1, page)
	found, more, err := a.list(ctx, Filter{Tag: c.Query("tag"), Page: page})
	if err != nil {
		a.fail(c, err)
		return
	}
	link := func(n int) string {
		return "/?" + url.Values{"tag": {c.Query("tag")}, "page": {strconv.Itoa(n)}}.Encode()
	}
	if more {
		view["Older"] = link(page + 1)
	}
	if page > 1 {
		view["Newer"] = link(page - 1)
	}
	view["Posts"], view["Title"] = found, a.Name
	a.show(c, http.StatusOK, "home.html", view)
}

// read [Route]: GET /p/:slug
func (a *app) read(c *gin.Context) {
	post, err := a.one(c.Request.Context(), "slug", c.Param("slug"))
	if err == nil && !post.Published() {
		// Only writers see a draft.
		if user, ok := a.Auth.CurrentUser(c); !ok || !a.Perms.Can(user.ID, "blog", "manage") {
			err = errPost
		}
	}
	if err != nil {
		a.fail(c, err)
		return
	}
	var body bytes.Buffer
	if err := markdown.Convert([]byte(post.Body), &body); err != nil {
		a.fail(c, err)
		return
	}
	a.show(c, http.StatusOK, "post.html", gin.H{"Title": post.Title, "Post": post, "Body": template.HTML(body.String())})
}

// adminPosts [Route]: GET /admin/posts
func (a *app) adminPosts(c *gin.Context) {
	page, _ := strconv.Atoi(c.Query("page"))
	page = max(1, page)
	found, more, err := a.list(c.Request.Context(), Filter{Drafts: true, Page: page})
	if err != nil {
		a.fail(c, err)
		return
	}
	view := gin.H{"Title": "Posts", "Posts": found}
	if more {
		view["Older"] = fmt.Sprintf("/admin/posts?page=%d", page+1)
	}
	if page > 1 {
		view["Newer"] = fmt.Sprintf("/admin/posts?page=%d", page-1)
	}
	a.show(c, http.StatusOK, "posts.html", view)
}

// editPost [Route]: GET /admin/posts/:id
func (a *app) editPost(c *gin.Context) {
	if c.Param("id") == "new" {
		a.show(c, http.StatusOK, "edit.html", gin.H{"Title": "New post", "Post": Post{}, "ID": "new"})
		return
	}
	post, err := a.one(c.Request.Context(), "id", c.Param("id"))
	if err != nil {
		a.fail(c, err)
		return
	}
	a.show(c, http.StatusOK, "edit.html", gin.H{"Title": post.Title, "Post": post, "ID": post.ID})
}

// savePost [Route]: POST /admin/posts/:id
func (a *app) savePost(c *gin.Context) {
	var post Post
	id := c.Param("id")
	if id != "new" {
		var err error
		if post, err = a.one(c.Request.Context(), "id", id); err != nil {
			a.fail(c, err)
			return
		}
	}
	post.Title, post.Slug, post.Summary, post.Body, post.Image = c.PostForm("title"), c.PostForm("slug"), c.PostForm("summary"), c.PostForm("body"), c.PostForm("image")
	post.Tags = strings.Split(c.PostForm("tags"), ",")
	saved, err := a.save(c.Request.Context(), post, c.PostForm("publish") == "yes")
	var bad badPost
	if errors.As(err, &bad) {
		// The text stays in the form.
		a.show(c, http.StatusBadRequest, "edit.html", gin.H{"Title": "Not saved", "Post": saved, "ID": id, "Error": bad.Error()})
		return
	}
	if err != nil {
		a.fail(c, err)
		return
	}
	c.Redirect(http.StatusSeeOther, "/p/"+url.PathEscape(saved.Slug))
}

// deletePost [Route]: POST /admin/posts/:id/delete
func (a *app) deletePost(c *gin.Context) {
	if _, err := a.DB.DB.ExecContext(c.Request.Context(), a.sql("DELETE FROM blog_posts WHERE id = ?"), c.Param("id")); err != nil {
		a.fail(c, err)
		return
	}
	if _, err := a.DB.DB.ExecContext(c.Request.Context(), a.sql("DELETE FROM nz_comments WHERE topic = ?"), topic(c.Param("id"))); err != nil {
		a.fail(c, err)
		return
	}
	c.Redirect(http.StatusSeeOther, "/admin/posts")
}

// rssItem [Private]: one post in the feed.
type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	GUID        string `xml:"guid"`
	Date        string `xml:"pubDate"`
	Description string `xml:"description"`
}

// rss [Route]: GET /rss.xml
func (a *app) rss(c *gin.Context) {
	found, _, err := a.list(c.Request.Context(), Filter{})
	if err != nil {
		a.fail(c, err)
		return
	}
	feed := struct {
		XMLName xml.Name  `xml:"rss"`
		Version string    `xml:"version,attr"`
		Title   string    `xml:"channel>title"`
		Link    string    `xml:"channel>link"`
		About   string    `xml:"channel>description"`
		Items   []rssItem `xml:"channel>item"`
	}{Version: "2.0", Title: a.Name, Link: a.URL, About: appkit.EnvOr("BLOG_ABOUT", a.Name)}
	for _, p := range found {
		link := a.URL + "/p/" + url.PathEscape(p.Slug)
		feed.Items = append(feed.Items, rssItem{p.Title, link, link, p.PublishedAt.Format(time.RFC1123Z), p.Summary})
	}
	a.xml(c, "application/rss+xml; charset=utf-8", feed)
}

// sitemap [Route]: GET /sitemap.xml
func (a *app) sitemap(c *gin.Context) {
	found, err := a.posts(c.Request.Context(), "WHERE published_at > 0 ORDER BY published_at DESC LIMIT 50000")
	if err != nil {
		a.fail(c, err)
		return
	}
	type link struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod,omitempty"`
	}
	all := struct {
		XMLName xml.Name `xml:"http://www.sitemaps.org/schemas/sitemap/0.9 urlset"`
		Links   []link   `xml:"url"`
	}{Links: []link{{Loc: a.URL + "/"}}}
	for _, p := range found {
		all.Links = append(all.Links, link{a.URL + "/p/" + url.PathEscape(p.Slug), p.UpdatedAt.Format(time.RFC3339)})
	}
	a.xml(c, "application/xml; charset=utf-8", all)
}

// xml [Private]: writes XML with its first line.
func (a *app) xml(c *gin.Context, kind string, value any) {
	text, err := xml.Marshal(value)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.Data(http.StatusOK, kind, append([]byte(xml.Header), text...))
}

// Seed [Public]: adds example posts to an empty blog.
func (a *app) Seed(ctx context.Context) error {
	if found, _, err := a.list(ctx, Filter{Drafts: true}); err != nil || len(found) > 0 {
		fmt.Println("the blog has posts already, nothing added")
		return err
	}
	for _, p := range []Post{
		{Title: "How this blog works", Summary: "Write in Markdown, add images, publish.", Tags: []string{"blog"}, Body: "Posts are written in **Markdown**.\n\n## A list\n\n- one\n- two\n\n```go\nfmt.Println(\"hello\")\n```\n\n| Key | Value |\n| --- | --- |\n| a | 1 |\n"},
		{Title: "First day", Summary: "A short example post.", Tags: []string{"blog", "example"}, Body: "Change or delete this post in **Write**."},
	} {
		if _, err := a.save(ctx, p, true); err != nil {
			return err
		}
	}
	fmt.Println("example posts added")
	return nil
}
