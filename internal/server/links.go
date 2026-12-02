package server

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-tables/internal/store"
)

// Pocket Core app links (docs/links.md in pocket-homelab-core), Tables as
// the target: another Pocket app the person allowed in Core may act here for
// them with a pcx_ token, only within these scopes. Every route not listed
// in linkRoutes stays closed to it (403).

var linkOffers = []core.Offer{
	{Scope: "tables:read", Name: "See your tables", Description: "Read your bases, tables and rows (with their values by field name), search them, and see the rows with a date on a day or about a person — for your journal, search, a contact's page, dashboards and Pocket AI."},
	{Scope: "tables:write", Name: "Add rows to your tables", Description: "Add a row to one of your tables (an answer to a form, a step of an automation) and comment on a row. It may change only the rows that app added itself."},
	{Scope: scopePublish, Name: "Keep a base of its own", Description: "Make a new base of its own with its tables and fields, and add, change and remove the rows it put there (results it keeps up to date for you, such as Pocket Insights' analyses). It cannot see or change your other bases."},
}

// scopePublish lets an app keep a base of its own: it makes the base (marked
// as made by that app) and only ever reaches that base's tables and the rows
// it added there.
const scopePublish = "tables:publish"

// portable is what Pocket Move may copy out and bring in for a person
// (docs/move.md in pocket-homelab-core); Register adds move:export/import.
var portable = &core.Portable{
	Exports: []core.PortableExport{
		{Path: "/api/v1/export.json", File: "tables.json", Kind: core.KindPocket, Title: "Every base with its tables, fields, views, rows and links"},
	},
	Imports: []core.PortableImport{
		{Path: "/api/v1/import", Kind: core.KindPocket, Form: "file", Title: "Adds the bases from another box as new bases; bases already here are skipped"},
		{Path: "/api/v1/import", Kind: core.KindCSV, Form: "file", Title: "Makes a new base from a spreadsheet (CSV or TSV, the first row names the columns, types are guessed); the same file twice makes one base"},
	},
}

// capabilities is what Tables lets Pocket Search, Pocket Day and Pocket Hub
// do (docs/capabilities.md in pocket-homelab-core); Register adds the
// pocket:* offers, capabilities.go answers the routes.
var capabilities = core.Capabilities{
	Search: &core.Searchable{What: "Your tables by name, and their rows by anything written in them", Kinds: []string{"table", "row"}, Bangs: []string{"tables", "table"}},
	Day:    &core.DayFeed{Label: "Tables", One: "row", Many: "rows", What: "The rows you added or changed that day, and the rows with a date on it"},
	Widget: &core.Widget{Title: "Tables", What: "The tables you touched last, and how many of their rows were added or changed in the last week"},
}

type linkRoute struct {
	methods string
	path    *regexp.Regexp
	scope   string // "" = any linked app
}

var linkRoutes = []linkRoute{
	{"GET", regexp.MustCompile(`^/api/v1/auth/me$`), ""},
	{"GET", regexp.MustCompile(`^/api/v1/(bases|summary|search|lookup|today|day/\d{4}-\d{2}-\d{2})$`), "tables:read"},
	{"GET", regexp.MustCompile(`^/api/v1/tables/\d+(/records|/export\.csv)?$`), "tables:read"},
	{"GET", regexp.MustCompile(`^/api/v1/records/\d+$`), "tables:read"},
	{"POST", regexp.MustCompile(`^/api/v1/tables/\d+/records(/batch)?$`), "tables:write"},
	{"PUT", regexp.MustCompile(`^/api/v1/records/\d+$`), "tables:write"},
	{"POST", regexp.MustCompile(`^/api/v1/records/\d+/comments$`), "tables:write"},
	// tables:publish: only the app's own base (checked in publishOwns)
	{"POST", regexp.MustCompile(`^/api/v1/bases/build$`), scopePublish},
	{"GET", regexp.MustCompile(`^/api/v1/tables/\d+$`), scopePublish},
	{"POST", regexp.MustCompile(`^/api/v1/tables/\d+/records(/batch)?$`), scopePublish},
	{"PUT", regexp.MustCompile(`^/api/v1/records/\d+$`), scopePublish},
	{"DELETE", regexp.MustCompile(`^/api/v1/records/\d+$`), scopePublish},
}

// appTemplate marks a base as made by an app (Base.Template).
func appTemplate(slug string) string { return "app:" + slug }

var (
	reSheetPath  = regexp.MustCompile(`^/api/v1/tables/(\d+)(/|$)`)
	reRecordPath = regexp.MustCompile(`^/api/v1/records/(\d+)$`)
)

// publishOwns checks a request that only tables:publish allows: a table must
// belong to a base the app made, a row must be one the app added there.
// Making a base is checked by the build handler itself.
func (s *Server) publishOwns(ctx context.Context, uid int64, slug string, r *http.Request) bool {
	ownsSheet := func(id int64) bool {
		sh, err := s.store.GetSheet(ctx, uid, id)
		if err != nil {
			return false
		}
		b, err := s.store.GetBase(ctx, uid, sh.BaseID)
		return err == nil && b.Template == appTemplate(slug)
	}
	if m := reSheetPath.FindStringSubmatch(r.URL.Path); m != nil {
		id, _ := strconv.ParseInt(m[1], 10, 64)
		return ownsSheet(id)
	}
	if m := reRecordPath.FindStringSubmatch(r.URL.Path); m != nil {
		id, _ := strconv.ParseInt(m[1], 10, 64)
		rec, err := s.store.GetRecord(ctx, uid, id)
		return err == nil && rec.Source == slug && ownsSheet(rec.SheetID)
	}
	return r.URL.Path == "/api/v1/bases/build"
}

var errLinkScope = errors.New("outside the link's scope")

// linkAllows reports whether a link token with these scopes may make this request.
func linkAllows(scopes []string, r *http.Request) bool {
	if portable.LinkAllows(scopes, r) || capabilities.LinkAllows(scopes, r) {
		return true
	}
	for _, lr := range linkRoutes {
		if !strings.Contains(" "+lr.methods+" ", " "+r.Method+" ") || !lr.path.MatchString(r.URL.Path) {
			continue
		}
		if lr.scope == "" {
			return true
		}
		for _, sc := range scopes {
			if sc == lr.scope {
				return true
			}
		}
	}
	return false
}

// linkUser validates a pcx_ token, checks the route against its scopes and
// maps it to the person it acts for. The second value is the acting app's slug.
func (s *Server) linkUser(ctx context.Context, tok string, r *http.Request) (*store.User, string, error) {
	in, err := s.core.Introspect(ctx, tok)
	if err != nil {
		return nil, "", err
	}
	if !in.Active || !in.Delegated() || in.Audience != "tables" || in.User == nil || in.User.Email == "" || in.App == nil || in.App.Slug == "" {
		return nil, "", http.ErrNoCookie
	}
	scopes := strings.Fields(in.Scope)
	if !linkAllows(scopes, r) {
		return nil, "", errLinkScope
	}
	u, err := s.coreIdentityUser(ctx, in)
	if err != nil || u == nil {
		return u, in.App.Slug, err
	}
	// allowed only by tables:publish: only the app's own base and rows
	var others []string
	for _, sc := range scopes {
		if sc != scopePublish {
			others = append(others, sc)
		}
	}
	if !linkAllows(others, r) && !s.publishOwns(ctx, u.ID, in.App.Slug, r) {
		return nil, "", errLinkScope
	}
	return u, in.App.Slug, nil
}

const linkAppKey ctxKey = 2

// linkApp is the acting app's slug when the request came in on a link token.
func linkApp(ctx context.Context) string {
	a, _ := ctx.Value(linkAppKey).(string)
	return a
}
