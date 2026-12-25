package main

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type visitor struct {
	a       *app
	cookies map[string]*http.Cookie
}

func (v *visitor) do(t *testing.T, method, path, kind string, body io.Reader, status int) string {
	t.Helper()
	r := httptest.NewRequest(method, path, body)
	r.Header.Set("Content-Type", kind)
	for _, c := range v.cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	v.a.Router.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		v.cookies[c.Name] = c
	}
	if w.Code != status {
		t.Fatalf("%s %s: %d, want %d: %s", method, path, w.Code, status, w.Body)
	}
	return w.Header().Get("Location") + w.Body.String()
}

func (v *visitor) get(t *testing.T, path string, status int) string {
	t.Helper()
	return v.do(t, "GET", path, "", nil, status)
}

func (v *visitor) post(t *testing.T, path string, form url.Values, status int) string {
	t.Helper()
	return v.do(t, "POST", path, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()), status)
}

func (v *visitor) upload(t *testing.T, status int) string {
	t.Helper()
	var body, picture bytes.Buffer
	_ = png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 900, 900)))
	form := multipart.NewWriter(&body)
	part, _ := form.CreateFormFile("file", "a.png")
	_, _ = part.Write(picture.Bytes())
	form.Close()
	return v.do(t, "POST", "/api/files?public=1", form.FormDataContentType(), &body, status)
}

func TestBlogStory(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for name, value := range map[string]string{"DATA_DIR": t.TempDir(), "SESSION_KEY": strings.Repeat("k", 32), "ADMIN_EMAILS": "root@example.com", "ADMIN_PASSWORD": "password1",
		"PUBLIC_BASE_URL": "http://localhost:8080", "DATABASE_URL": "", "S3_ENDPOINT": "", "SMTP_HOST": ""} {
		t.Setenv(name, value)
	}
	a, err := newApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close(t.Context()) })
	for range 2 {
		if err := a.Seed(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	user, err := a.Auth.AdminCreateUser(t.Context(), "ann@example.com", "ann", "password1")
	if err != nil {
		t.Fatal(err)
	}
	root, ann, guest := &visitor{a, map[string]*http.Cookie{}}, &visitor{a, map[string]*http.Cookie{}}, &visitor{a, map[string]*http.Cookie{}}
	root.post(t, "/api/login", url.Values{"email": {"root@example.com"}, "password": {"password1"}}, 303)
	ann.post(t, "/api/login", url.Values{"email": {"ann@example.com"}, "password": {"password1"}}, 303)

	guest.get(t, "/admin/posts", 303)
	ann.get(t, "/admin/posts", 403)
	ann.post(t, "/admin/posts/new", url.Values{"title": {"x"}}, 403)
	ann.upload(t, 403)
	root.upload(t, 201)

	form := url.Values{"title": {"សួស្តី <b>World</b>"}, "body": {"Hi **you** <script>alert(1)</script> [x](javascript:alert(1))"}, "tags": {"Go, web,go,, 100%"}, "publish": {"no"}}
	draft := root.post(t, "/admin/posts/new", form, 303)
	slug, _ := url.PathUnescape(strings.TrimPrefix(draft, "/p/"))
	if slug != "សួស្តី-b-world-b" {
		t.Fatal(slug)
	}
	guest.get(t, draft, 404)
	ann.get(t, draft, 404)
	if strings.Contains(guest.get(t, "/", 200)+guest.get(t, "/rss.xml", 200)+guest.get(t, "/sitemap.xml", 200)+guest.get(t, "/?q=World", 200), "World</a>") {
		t.Error("a draft is public")
	}
	page := root.get(t, draft, 200)
	id := regexp.MustCompile(`/admin/posts/(\w+)"`).FindStringSubmatch(page)[1]
	form.Set("publish", "yes")
	root.post(t, "/admin/posts/"+id, form, 303)
	page = guest.get(t, draft, 200)
	if !strings.Contains(page, "<strong>you</strong>") || strings.Contains(page, "<script>alert") || strings.Contains(page, "javascript:") || strings.Contains(page, "<b>World") {
		t.Error(page)
	}
	if strings.Contains(page, "/admin/") {
		t.Error("a guest sees the edit link")
	}
	for path, want := range map[string]string{"/?tag=go": "World", "/?tag=100": "World", "/?q=World": "World", "/?q=first+day": "First day", "/rss.xml": "http://localhost:8080" + draft, "/sitemap.xml": "http://localhost:8080" + draft, "/robots.txt": "Sitemap: http://localhost:8080/"} {
		if !strings.Contains(guest.get(t, path, 200), want) {
			t.Error(path, "has no", want)
		}
	}
	if text := guest.get(t, "/?tag=%25", 200); strings.Contains(text, "First day") && strings.Contains(text, "#%") == false {
		t.Error("a sign in a tag finds every post")
	}
	if text := root.post(t, "/admin/posts/new", url.Values{"title": {"First day"}, "body": {"keep my text"}}, 400); !strings.Contains(text, "keep my text") || !strings.Contains(text, "Another post") {
		t.Error("the text is lost: ", text)
	}
	for i := range 12 {
		root.post(t, "/admin/posts/new", url.Values{"title": {strings.Repeat("n", i+1)}, "publish": {"yes"}}, 303)
	}
	if first, second := guest.get(t, "/", 200), guest.get(t, "/?page=2", 200); strings.Count(first, "<article") != 10 || strings.Count(second, "<article") != 5 || !strings.Contains(second, "Newer posts") {
		t.Error("pages are wrong")
	}
	root.post(t, "/admin/posts/"+id+"/delete", nil, 303)
	guest.get(t, draft, 404)
	guest.get(t, "/web/blog.css", 200)
	guest.get(t, "/admin/posts/zzz", 303)
	root.get(t, "/admin/posts/zzz", 404)

	posts, _, err := a.list(t.Context(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	say := func(v *visitor, topic string, status int) {
		t.Helper()
		v.do(t, "POST", "/api/comments", "application/json", strings.NewReader(`{"topic":"`+topic+`","text":"nice <b>post</b>"}`), status)
	}
	say(guest, "post:"+posts[0].ID, 401)
	say(ann, "post:none", 403)
	say(ann, "post:"+posts[0].ID, 200)
	list := "/api/comments?topic=post:" + posts[0].ID
	if strings.Contains(guest.get(t, list, 200), "nice") {
		t.Error("a comment is public before the check")
	}
	ann.get(t, "/admin/comments", 403)
	comment := regexp.MustCompile(`/admin/comments/(\w+)`).FindString(root.get(t, "/admin/comments", 200))
	root.post(t, comment, url.Values{"do": {"show"}, "reply": {"thanks"}}, 303)
	if text := guest.get(t, list, 200); !strings.Contains(text, "nice") || !strings.Contains(text, "thanks") {
		t.Error("the comment is missing: ", text)
	}
	guest.do(t, "POST", "/api/newsletter", "application/json", strings.NewReader(`{"email":"new@example.com"}`), 200)
	ann.post(t, "/admin/posts/"+posts[0].ID+"/news", nil, 403)
	root.post(t, "/admin/posts/"+posts[0].ID+"/news", nil, 200)
	root.post(t, "/admin/posts/none/news", nil, 404)

	ann.do(t, "PUT", "/api/users/me", "application/json", strings.NewReader(`{"phone":"012 345 678"}`), 200)
	ann.get(t, "/api/users", 403)
	if list := root.get(t, "/api/users", 200); !strings.Contains(list, "012 345 678") || strings.Count(list, `"id"`) != 2 {
		t.Error("the owner does not see every user: ", list)
	}
	if err := a.Auth.AdminDeleteUser(t.Context(), user.ID); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(guest.get(t, list, 200), "nice") {
		t.Error("comments left")
	}
	if strings.Contains(root.get(t, "/api/users", 200), "012 345 678") {
		t.Error("details left")
	}
}
