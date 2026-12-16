package model

import (
	"html/template"
	"time"
)

type Tag struct {
	ID    int64
	Name  string
	Count int
}
type Post struct {
	ID                              int64
	Title, Content, PlainText, Slug string
	ExternalURL                     string
	CreatedAt, UpdatedAt            time.Time
	IsPage                          bool
	Tags                            []Tag
}

type SearchResult struct {
	Post                           Post
	Score                          float64
	TitleSegments, ExcerptSegments []Segment
}
type Segment struct {
	Text string
	Hit  bool
}

type PageData struct {
	Title                                string
	TemplateName                         string
	LocalHead                            template.HTML
	Year                                 int
	Config                               struct{ SiteTitle, Description, SiteURL, FaviconURL string }
	Pages                                []Post
	Posts                                []Post
	Post                                 Post
	Tag                                  Tag
	Tags                                 []Tag
	Content                              string
	Query                                string
	TotalResults                         int
	SearchResults                        []SearchResult
	Page, PagesCount, PrevPage, NextPage int
	HasPrev, HasNext                     bool
	ViewType                             string
	ReturnTo                             string
	FormURL                              string
	FormTags                             string
	Flash                                string
	CSRF                                 string
	AdminLayout                          bool
}
