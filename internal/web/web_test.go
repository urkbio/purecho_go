package web

import (
	"bytes"
	"fmt"
	"html/template"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"purecho-go/internal/auth"
	"purecho-go/internal/config"
	"purecho-go/internal/model"
	"purecho-go/internal/store"
)

func TestIndexPagesAndSearchAcrossAllArticles(t *testing.T) {
	dataDir := t.TempDir()
	db, err := store.Open(filepath.Join(dataDir, "blog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for i := 1; i <= 20; i++ {
		p := model.Post{Title: fmt.Sprintf("Entry %02d", i), Slug: fmt.Sprintf("entry-%02d", i), Content: "**Ärger** in the body",
			CreatedAt: time.Date(2025, time.January, i, 0, 0, 0, 0, time.UTC)}
		switch i {
		case 1:
			p.Title = "Ärger title and body"
		case 2:
			p.Title, p.Content = "Ärger title only", "Other text"
		}
		if err := db.SavePost(t.Context(), &p, []string{fmt.Sprintf("tag-%02d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SavePost(t.Context(), &model.Post{Title: "Ärger standalone", Content: "Ärger body", Slug: "standalone", IsPage: true}, nil); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Title: "Purecho", Secret: "index test secret"}
	app, err := New(db, cfg, filepath.Join("..", "..", "templates"), filepath.Join("..", "..", "static"), dataDir, auth.Manager{Secret: cfg.Secret})
	if err != nil {
		t.Fatal(err)
	}
	handler := app.Handler()
	for _, tc := range []struct {
		path, first, last, absent, tag string
		count                          int
	}{
		{"/", "entry-20", "entry-05", "entry-04", "tag-20", 16},
		{"/?page=2", "entry-04", "entry-01", "entry-05", "tag-01", 4},
		{"/?page=999", "entry-04", "entry-01", "entry-05", "tag-01", 4},
		{"/?q=%C3%A4rger", "entry-01", "entry-07", "entry-06", "tag-01", 16},
		{"/?page=2&q=%C3%A4rger", "entry-06", "entry-03", "entry-07", "tag-03", 4},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			body := w.Body.String()
			links := regexp.MustCompile(`href="/post/([^"]+)"`).FindAllStringSubmatch(body, -1)
			if w.Code != http.StatusOK || len(links) != tc.count || links[0][1] != tc.first || links[len(links)-1][1] != tc.last {
				t.Fatalf("unexpected article links: status=%d, links=%v", w.Code, links)
			}
			if strings.Contains(body, `href="/post/`+tc.absent+`"`) || !strings.Contains(body, `href="/tag/`+tc.tag+`"`) || !strings.Contains(body, `href="/page/standalone"`) {
				t.Fatal("incorrect page articles, tags, or navigation")
			}
			if strings.Contains(tc.path, "q=") && (!strings.Contains(body, "共找到 20 篇文章") || !strings.Contains(body, "<mark>Ärger</mark>")) {
				t.Fatal("missing global result count or search highlighting")
			}
			if tc.path == "/?q=%C3%A4rger" && (links[1][1] != "entry-02" || links[2][1] != "entry-20") {
				t.Fatal("search priority or chronological tie order changed")
			}
		})
	}
}

func TestPublicRoutesAndAdminProtection(t *testing.T) {
	root := filepath.Join("..", "..")
	dataDir := t.TempDir()
	db, err := store.Open(filepath.Join(dataDir, "blog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.SavePost(t.Context(), &model.Post{Title: "Hello Go", Content: "**markdown**", Slug: "hello-go"}, []string{"go"}); err != nil {
		t.Fatal(err)
	}
	if err := db.SavePost(t.Context(), &model.Post{Title: "Markdown page", Content: "**Page content**", Slug: "about", IsPage: true}, []string{"go"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.Exec(`UPDATE post SET updated_at=NULL WHERE slug='about'`); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Title: "PurEcho", SiteURL: "http://localhost", Secret: "test secret", FaviconURL: "/favicon.ico"}
	app, err := New(db, cfg, filepath.Join(root, "templates"), filepath.Join(root, "static"), filepath.Join(dataDir, "backups"), auth.Manager{Secret: cfg.Secret})
	if err != nil {
		t.Fatal(err)
	}
	app.localHead = template.HTML(`<meta name="test-custom-head" content="loaded">`)
	h := app.Handler()
	for _, tc := range []struct {
		path, want string
		code       int
	}{{"/", "Hello Go", 200}, {"/post/hello-go", "<strong>markdown</strong>", 200}, {"/page/about", "<strong>Page content</strong>", 200}, {"/post/about", "/page/about", 301}, {"/tag/go", "Hello Go", 200}, {"/feed.xml", "<rss version=", 200}, {"/sitemap.xml", "<urlset", 200}, {"/admin/posts", "/login", 303}} {
		r := httptest.NewRequest("GET", tc.path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Errorf("GET %s status=%d want %d body=%s", tc.path, w.Code, tc.code, w.Body.String())
			continue
		}
		if !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("GET %s missing %q in body", tc.path, tc.want)
		}
		if tc.path == "/" && strings.Contains(w.Body.String(), "<h1>PurEcho</h1>") {
			t.Errorf("home page rendered a duplicate site title above navigation")
		}
		if tc.path == "/" && !strings.Contains(w.Body.String(), "class=\"post-header\"") {
			t.Errorf("home post is missing the original post-header layout")
		}
		if tc.path == "/" && !strings.Contains(w.Body.String(), `<meta name="test-custom-head" content="loaded">`) {
			t.Errorf("custom head code was not rendered")
		}
		if strings.Contains(w.Body.String(), "0001-01-01") {
			t.Errorf("GET %s exposed a zero timestamp", tc.path)
		}
	}
	tags, err := db.Tags(t.Context())
	if err != nil || len(tags) != 1 || tags[0].Count != 1 {
		t.Fatalf("tag count includes pages: %v, %v", tags, err)
	}
}

func TestLoadLocalHeadReadsRawCodeAndAllowsMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "_local_head.html")
	custom := `<script>window.counter = {{ legacyTemplateToken }};</script>`
	if err := os.WriteFile(path, []byte(custom), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := loadLocalHead(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != custom {
		t.Fatalf("custom head was modified: %q", got)
	}
	missing, err := loadLocalHead(filepath.Join(t.TempDir(), "missing.html"))
	if err != nil || missing != "" {
		t.Fatalf("missing optional file returned %q, %v", missing, err)
	}
}

func TestAdminLoginAndWriteWithCSRF(t *testing.T) {
	root := filepath.Join("..", "..")
	dataDir := t.TempDir()
	db, err := store.Open(filepath.Join(dataDir, "blog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	password, err := db.CreateInitialAdminIfNeeded()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Title: "PurEcho", SiteURL: "http://localhost", Secret: "test secret", FaviconURL: "/favicon.ico"}
	app, err := New(db, cfg, filepath.Join(root, "templates"), filepath.Join(root, "static"), filepath.Join(dataDir, "backups"), auth.Manager{Secret: cfg.Secret})
	if err != nil {
		t.Fatal(err)
	}
	h := app.Handler()
	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest("GET", "/login", nil))
	token := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(get.Body.String())
	if len(token) != 2 {
		t.Fatal("login page did not render a CSRF token")
	}
	var csrf *http.Cookie
	for _, c := range get.Result().Cookies() {
		if c.Name == "purecho_csrf" {
			csrf = c
		}
	}
	if csrf == nil {
		t.Fatal("CSRF cookie was not set")
	}
	post := func(path string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	login := url.Values{"csrf_token": {token[1]}, "password": {password}}
	logged := post("/login", login, csrf)
	if logged.Code != http.StatusSeeOther {
		t.Fatalf("login status=%d body=%s", logged.Code, logged.Body.String())
	}
	var session *http.Cookie
	for _, c := range logged.Result().Cookies() {
		if c.Name == "purecho_auth" {
			session = c
		}
	}
	if session == nil {
		t.Fatal("login did not issue an auth cookie")
	}
	publicHome := httptest.NewRecorder()
	publicRequest := httptest.NewRequest("GET", "/", nil)
	publicRequest.AddCookie(session)
	h.ServeHTTP(publicHome, publicRequest)
	if publicHome.Code != http.StatusOK || !strings.Contains(publicHome.Body.String(), "class=\"navigation\"") || strings.Contains(publicHome.Body.String(), "class=\"sidebar\"") {
		t.Fatalf("authenticated homepage should keep the public layout, status=%d body=%s", publicHome.Code, publicHome.Body.String())
	}
	adminPage := httptest.NewRecorder()
	adminRequest := httptest.NewRequest("GET", "/admin/posts", nil)
	adminRequest.AddCookie(session)
	adminRequest.AddCookie(csrf)
	h.ServeHTTP(adminPage, adminRequest)
	if adminPage.Code != http.StatusOK || !strings.Contains(adminPage.Body.String(), "class=\"sidebar\"") || !strings.Contains(adminPage.Body.String(), "class=\"admin-container\"") {
		t.Fatalf("admin page did not render original sidebar layout, status=%d body=%s", adminPage.Code, adminPage.Body.String())
	}
	form := url.Values{"csrf_token": {token[1]}, "title": {"Created through admin"}, "slug": {"created-through-admin"}, "content": {"admin body"}, "tags": {"go"}}
	written := post("/admin/write", form, csrf, session)
	if written.Code != http.StatusSeeOther {
		t.Fatalf("write status=%d body=%s", written.Code, written.Body.String())
	}
	form.Set("tags", "unsaved-tag")
	retry := post("/admin/write", form, csrf, session)
	if retry.Code != http.StatusOK || !strings.Contains(retry.Body.String(), `value="unsaved-tag"`) {
		t.Fatal("duplicate slug error did not preserve the submitted tags")
	}
	form.Set("slug", "invalid-tag-example")
	form.Set("tags", ".")
	invalidTag := post("/admin/write", form, csrf, session)
	if invalidTag.Code != http.StatusOK || !strings.Contains(invalidTag.Body.String(), "标签不能使用单个点或两个点") {
		t.Fatal("dot tag was accepted")
	}
	page := httptest.NewRecorder()
	h.ServeHTTP(page, httptest.NewRequest("GET", "/post/created-through-admin", nil))
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Created through admin") {
		t.Fatalf("written post unavailable, status=%d body=%s", page.Code, page.Body.String())
	}
	populatedAdmin := httptest.NewRecorder()
	populatedRequest := httptest.NewRequest("GET", "/admin/posts", nil)
	populatedRequest.AddCookie(session)
	populatedRequest.AddCookie(csrf)
	h.ServeHTTP(populatedAdmin, populatedRequest)
	if populatedAdmin.Code != http.StatusOK || !strings.Contains(populatedAdmin.Body.String(), "Created through admin") {
		t.Fatalf("admin list did not render a populated post row, status=%d body=%s", populatedAdmin.Code, populatedAdmin.Body.String())
	}
	tagList := httptest.NewRecorder()
	tagRequest := httptest.NewRequest("GET", "/api/tags", nil)
	tagRequest.AddCookie(session)
	h.ServeHTTP(tagList, tagRequest)
	if tagList.Code != http.StatusOK || !strings.Contains(tagList.Body.String(), `"tags":["go"]`) {
		t.Fatalf("tag suggestion API returned status=%d body=%s", tagList.Code, tagList.Body.String())
	}
	created, err := db.GetPost(t.Context(), "created-through-admin", false)
	if err != nil {
		t.Fatal(err)
	}
	editPage := httptest.NewRecorder()
	editRequest := httptest.NewRequest("GET", "/edit/"+strconv.FormatInt(created.ID, 10), nil)
	editRequest.AddCookie(session)
	editRequest.AddCookie(csrf)
	h.ServeHTTP(editPage, editRequest)
	if editPage.Code != http.StatusOK || !strings.Contains(editPage.Body.String(), `name="slug" value="created-through-admin"`) || !strings.Contains(editPage.Body.String(), "<h1>编辑文章</h1>") || !strings.Contains(editPage.Body.String(), `href="/admin/posts" class="button">返回管理页面`) {
		t.Fatalf("edit page did not show the editable current slug, status=%d body=%s", editPage.Code, editPage.Body.String())
	}
	editForm := url.Values{"csrf_token": {token[1]}, "title": {"Created through admin"}, "slug": {"renamed-through-admin"}, "content": {"admin body"}, "tags": {"go"}}
	edited := post("/edit/"+strconv.FormatInt(created.ID, 10), editForm, csrf, session)
	if edited.Code != http.StatusSeeOther {
		t.Fatalf("edit status=%d body=%s", edited.Code, edited.Body.String())
	}
	if edited.Header().Get("Location") != "/admin/posts" {
		t.Fatalf("post edit returned to %q, want /admin/posts", edited.Header().Get("Location"))
	}
	if _, err := db.GetPost(t.Context(), "renamed-through-admin", false); err != nil {
		t.Fatalf("edited slug was not saved: %v", err)
	}
	pagePost := model.Post{Title: "About page", Content: "about", Slug: "about-page", IsPage: true}
	if err := db.SavePost(t.Context(), &pagePost, nil); err != nil {
		t.Fatal(err)
	}
	pagePost, err = db.GetPost(t.Context(), "about-page", true)
	if err != nil {
		t.Fatal(err)
	}
	pagesList := httptest.NewRecorder()
	pagesRequest := httptest.NewRequest("GET", "/admin/pages", nil)
	pagesRequest.AddCookie(session)
	pagesRequest.AddCookie(csrf)
	h.ServeHTTP(pagesList, pagesRequest)
	if pagesList.Code != http.StatusOK || !strings.Contains(pagesList.Body.String(), "?return_to=/admin/pages") {
		t.Fatalf("pages list did not preserve its return path, status=%d body=%s", pagesList.Code, pagesList.Body.String())
	}
	if strings.Contains(pagesList.Body.String(), `class="post-tags"`) {
		t.Fatal("page management list displayed a tag section")
	}
	editPageRequest := httptest.NewRequest("GET", "/edit/"+strconv.FormatInt(pagePost.ID, 10)+"?return_to=/admin/pages", nil)
	editPageRequest.AddCookie(session)
	editPageRequest.AddCookie(csrf)
	pageEditView := httptest.NewRecorder()
	h.ServeHTTP(pageEditView, editPageRequest)
	if !strings.Contains(pageEditView.Body.String(), `name="return_to" value="/admin/pages"`) || !strings.Contains(pageEditView.Body.String(), "<h1>编辑页面</h1>") || !strings.Contains(pageEditView.Body.String(), `href="/admin/pages" class="button">返回管理页面`) {
		t.Fatalf("page editor did not retain return path: %s", pageEditView.Body.String())
	}
	if !strings.Contains(pageEditView.Body.String(), `id="tags-group" data-hide-for-page="true" hidden`) {
		t.Fatal("page editor did not hide the tag input")
	}
	pageEditForm := url.Values{"csrf_token": {token[1]}, "return_to": {"/admin/pages"}, "title": {pagePost.Title}, "slug": {pagePost.Slug}, "content": {pagePost.Content}, "is_page": {"1"}, "tags": {"ignored-page-tag"}}
	pageEdited := post("/edit/"+strconv.FormatInt(pagePost.ID, 10), pageEditForm, csrf, session)
	if pageEdited.Code != http.StatusSeeOther || pageEdited.Header().Get("Location") != "/admin/pages" {
		t.Fatalf("page edit status=%d returned to %q, want /admin/pages; body=%s", pageEdited.Code, pageEdited.Header().Get("Location"), pageEdited.Body.String())
	}
	savedPage, err := db.GetByID(t.Context(), pagePost.ID)
	if err != nil || len(savedPage.Tags) != 0 {
		t.Fatalf("page save attached tags: %v, %v", savedPage.Tags, err)
	}

	deleted := post("/delete/"+strconv.FormatInt(pagePost.ID, 10), url.Values{"csrf_token": {token[1]}}, csrf, session)
	if deleted.Code != http.StatusSeeOther || deleted.Header().Get("Location") != "/admin/pages" {
		t.Fatalf("delete page: %d, %s", deleted.Code, deleted.Header().Get("Location"))
	}

	var body bytes.Buffer
	upload := multipart.NewWriter(&body)
	_ = upload.WriteField("csrf_token", token[1])
	file, err := upload.CreateFormFile("file", "backup.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = file.Write([]byte(`{"posts":[{"title":"Imported","slug":"imported"}],"tags":[]}`))
	if err := upload.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		authenticated, oversized bool
		want                     int
	}{
		{false, true, http.StatusSeeOther},
		{true, true, http.StatusRequestEntityTooLarge},
		{true, false, http.StatusSeeOther},
	} {
		request := httptest.NewRequest("POST", "/admin/import", bytes.NewReader(body.Bytes()))
		request.Header.Set("Content-Type", upload.FormDataContentType())
		request.AddCookie(csrf)
		if tc.authenticated {
			request.AddCookie(session)
		}
		if tc.oversized {
			request.ContentLength = 130 << 20
		}
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		if response.Code != tc.want {
			t.Fatalf("import response: %d, want %d", response.Code, tc.want)
		}
		if !tc.oversized {
			u, err := url.Parse(response.Header().Get("Location"))
			if err != nil || u.Path != "/admin/posts" || u.Query().Get("message") != "导入成功：1 条记录" {
				t.Fatalf("import success redirect: %v, %v", u, err)
			}
		}
	}

	external := "https://example.com/docs?reading=1&lang=zh#intro"
	externalForm := url.Values{"csrf_token": {token[1]}, "title": {"External docs"}, "is_page": {"1"}, "slug": {external}}
	externalCreated := post("/admin/write", externalForm, csrf, session)
	if externalCreated.Code != http.StatusSeeOther || externalCreated.Header().Get("Location") != "/admin/pages" {
		t.Fatalf("external page creation failed: %d %s", externalCreated.Code, externalCreated.Body.String())
	}
	pages, err := db.NavigationPages(t.Context())
	if err != nil || len(pages) != 1 || pages[0].ExternalURL != external {
		t.Fatalf("external navigation entry: %v, %v", pages, err)
	}
	link := pages[0]
	navigation := httptest.NewRecorder()
	h.ServeHTTP(navigation, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(navigation.Body.String(), `href="https://example.com/docs?reading=1&amp;lang=zh#intro" class="nav-item" target="_blank" rel="noopener noreferrer">External docs</a>`) {
		t.Fatal("external navigation does not link directly to the destination in a new tab")
	}
	redirect := httptest.NewRecorder()
	h.ServeHTTP(redirect, httptest.NewRequest("GET", "/page/"+link.Slug, nil))
	if redirect.Code != http.StatusFound || redirect.Header().Get("Location") != external {
		t.Fatalf("external page URL: %d %s", redirect.Code, redirect.Header().Get("Location"))
	}
	externalPost, err := db.GetPost(t.Context(), link.Slug, true)
	if err != nil {
		t.Fatal(err)
	}
	externalEditURL := "/edit/" + strconv.FormatInt(externalPost.ID, 10)
	externalForm.Set("slug", "javascript:alert(1)")
	if response := post(externalEditURL, externalForm, csrf, session); response.Code == http.StatusSeeOther {
		t.Fatal("external link accepted an unsafe URL scheme")
	}
	externalForm.Set("slug", "")
	externalForm.Set("content", "**Local page**")
	if response := post(externalEditURL, externalForm, csrf, session); response.Code != http.StatusSeeOther {
		t.Fatalf("could not restore external link to a local page: %s", response.Body.String())
	}
	local := httptest.NewRecorder()
	h.ServeHTTP(local, httptest.NewRequest("GET", "/page/"+link.Slug, nil))
	if local.Code != http.StatusOK || !strings.Contains(local.Body.String(), "<strong>Local page</strong>") {
		t.Fatalf("restored local page: %d", local.Code)
	}

	about := url.Values{"csrf_token": {token[1]}, "title": {"About"}, "is_page": {"1"}, "slug": {"about"}, "content": {"About text"}}
	if response := post("/admin/write", about, csrf, session); response.Code != http.StatusSeeOther {
		t.Fatalf("create local about page: %s", response.Body.String())
	}
	originalAbout, err := db.GetPost(t.Context(), "about", true)
	if err != nil {
		t.Fatal(err)
	}
	aboutEditURL := "/edit/" + strconv.FormatInt(originalAbout.ID, 10)
	about.Set("slug", external)
	if response := post(aboutEditURL, about, csrf, session); response.Code != http.StatusSeeOther {
		t.Fatalf("convert about page to external link: %s", response.Body.String())
	}
	converted, err := db.GetByID(t.Context(), originalAbout.ID)
	if err != nil || !strings.HasPrefix(converted.Slug, "link-") || converted.ExternalURL != external {
		t.Fatalf("converted page has incorrect slug or destination: %+v, %v", converted, err)
	}
	about.Set("slug", "https://example.com/updated")
	if response := post(aboutEditURL, about, csrf, session); response.Code != http.StatusSeeOther {
		t.Fatalf("update external destination: %s", response.Body.String())
	}
	updated, err := db.GetByID(t.Context(), originalAbout.ID)
	if err != nil || updated.Slug != converted.Slug || updated.ExternalURL != about.Get("slug") {
		t.Fatalf("external destination update changed slug or did not save: %+v, %v", updated, err)
	}
	about.Set("slug", "about")
	if response := post("/admin/write", about, csrf, session); response.Code != http.StatusSeeOther {
		t.Fatalf("old slug was not released: %s", response.Body.String())
	}

	changeURL := "/change-password"
	change := url.Values{"csrf_token": {token[1]}, "old_password": {password}, "new_password": {"short"}}
	getChange := httptest.NewRequest("GET", changeURL+"?"+change.Encode(), nil)
	getChange.AddCookie(session)
	rejected := httptest.NewRecorder()
	h.ServeHTTP(rejected, getChange)
	if rejected.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET change password: %d", rejected.Code)
	}
	post(changeURL, change, csrf, session)
	if !db.CheckPassword(password) {
		t.Fatal("short password was accepted")
	}
	change.Set("new_password", "new-password")
	changed := post(changeURL, change, csrf, session)
	if changed.Code != http.StatusSeeOther || !db.CheckPassword("new-password") {
		t.Fatalf("valid password change: %d", changed.Code)
	}
	oldSession := httptest.NewRequest("GET", "/admin/posts", nil)
	oldSession.AddCookie(session)
	denied := httptest.NewRecorder()
	h.ServeHTTP(denied, oldSession)
	if denied.Code != http.StatusSeeOther || denied.Header().Get("Location") != "/login" {
		t.Fatal("old session still worked after password change")
	}

	loginSession := func() *http.Cookie {
		result := post("/login", url.Values{"csrf_token": {token[1]}, "password": {"new-password"}}, csrf)
		for _, cookie := range result.Result().Cookies() {
			if cookie.Name == "purecho_auth" && cookie.Value != "" {
				return cookie
			}
		}
		t.Fatalf("login did not issue a session: %d", result.Code)
		return nil
	}
	loggedOut := loginSession()
	unexpired := loginSession()
	if loggedOut.Value == unexpired.Value {
		t.Fatal("different logins reused the same session")
	}
	if response := post("/logout", url.Values{"csrf_token": {token[1]}}, csrf, loggedOut); response.Code != http.StatusSeeOther {
		t.Fatalf("logout status: %d", response.Code)
	}
	adminResponse := func(cookie *http.Cookie) int {
		t.Helper()
		r := httptest.NewRequest("GET", "/admin/posts", nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if adminResponse(loggedOut) != http.StatusSeeOther || adminResponse(unexpired) != http.StatusOK {
		t.Fatal("logout did not revoke only the intended session")
	}
	if _, err := db.DB.ExecContext(t.Context(), `UPDATE admin_session SET expires_at=0`); err != nil {
		t.Fatal(err)
	}
	if adminResponse(unexpired) != http.StatusSeeOther {
		t.Fatal("server accepted an expired session cookie")
	}
}
