package handlers

import (
	"encoding/xml"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"zenvosoft.com/stockist-finder-website/internal/domain"
	"zenvosoft.com/stockist-finder-website/internal/platform/fault"
	"zenvosoft.com/stockist-finder-website/internal/platform/store"
	"zenvosoft.com/stockist-finder-website/internal/platform/web"
)

// public is what the layout of the website needs on every page.
type public struct {
	Site        domain.Settings
	Description string
	Canonical   string // address for search engines, empty if none is set
	NoIndex     bool
	LD          any // structured data for search engines
}

// fresh lets browsers and proxies keep a public page for five minutes.
type fresh struct{ http.ResponseWriter }

func (w fresh) WriteHeader(code int) {
	if code == http.StatusOK {
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Header().Set("Vary", "Cookie")
	}
	w.ResponseWriter.WriteHeader(code)
}

// site prepares a public page.
func (h *handler) site(c *web.Ctx, path, description string) (*domain.Index, public, error) {
	x, err := h.svc.Site()
	if err != nil {
		return nil, public{}, err
	}
	// A page made from the position of a visitor must not stay in a cache.
	if c.User.ID == 0 && c.Query("near") == "" {
		c.W = fresh{c.W}
	}
	p := public{Site: x.Settings, Description: description}
	if x.Settings.Address != "" {
		p.Canonical = x.Settings.Address + path
	}
	return x, p, nil
}

// storeLink is the address of a search with other values.
func storeLink(values url.Values) string { return "/stores?" + values.Encode() }

func townLink(t domain.Town) string {
	v := url.Values{"town": {t.Name}}
	if t.Region != "" {
		v.Set("region", t.Region)
	}
	if t.Country != "" {
		v.Set("country", t.Country)
	}
	return storeLink(v)
}

type choice struct {
	Label, Detail, Link string
}

type storesPage struct {
	public
	F        *web.Form
	Radii    []web.Option
	Products []web.Option
	Asked    bool   // the visitor searched for something
	Near     string // name of the point of the search
	Choices  []choice
	Hits     []domain.Hit
	Far      []domain.Hit // the nearest shops outside the radius
	Listed   []domain.Entry
	Online   []domain.Shop
	Pager    web.Pager
	Radius   float64
	Town     string
	Total    int
}

func productOptions(list []domain.Product) (out []web.Option) {
	for _, p := range list {
		out = append(out, web.Option{Value: web.IDString(p.ID), Label: p.Name})
	}
	return out
}

func (h *handler) stores(c *web.Ctx) error {
	x, p, err := h.site(c, "/stores", "Search by town or postcode and see the nearest shops with address, opening hours and distance.")
	if err != nil {
		return err
	}
	d := storesPage{public: p, Products: productOptions(x.Products), Total: len(x.Shops)}
	values := map[string]string{}
	for _, k := range []string{"q", "product", "within", "place", "whole", "near", "town", "region", "country"} {
		values[k] = c.Query(k)
	}
	d.F = web.NewForm(values)
	product := d.F.ID("product", "Product", false)
	d.Radius = d.F.Float("within", "Distance", 0, 50000, false)
	place := d.F.ID("place", "Place", false)
	if !d.F.OK() {
		return formFault(d.F)
	}
	if values["within"] == "" {
		d.Radius = x.Settings.Radius
		d.F.Values.Set("within", web.FormatFloat(d.Radius))
	}
	found := false
	for _, n := range []float64{5, 10, 25, 50, 100} {
		found = found || n == d.Radius
		d.Radii = append(d.Radii, web.Option{Value: web.FormatFloat(n), Label: fmt.Sprintf("%g %s", n, x.Settings.Unit())})
	}
	if !found && d.Radius > 0 {
		d.Radii = append(d.Radii, web.Option{Value: web.FormatFloat(d.Radius), Label: fmt.Sprintf("%g %s", d.Radius, x.Settings.Unit())})
	}
	d.Radii = append(d.Radii, web.Option{Value: "0", Label: "any distance"})
	for _, o := range x.Online {
		if o.Sells(product) {
			d.Online = append(d.Online, o)
		}
	}

	title := "Find a shop near you"
	var spot domain.Spot
	switch {
	case values["near"] != "":
		if spot, err = domain.Position(values["near"]); err != nil {
			d.F.Absorb(err)
			d.NoIndex = true
			return c.RenderInvalid("stores", title, d)
		}
	case place != 0:
		var ok bool
		if spot, ok = x.Spot(place, values["whole"] == "1"); !ok {
			return store.ErrNotFound
		}
		d.F.Values.Set("q", spot.Label)
	case values["q"] != "":
		if len(values["q"]) > 100 {
			return fault.Invalid("q", "The search text is too long.")
		}
		spots := x.Find(values["q"])
		if len(spots) == 1 {
			spot = spots[0]
		}
		if len(spots) > 1 {
			for _, s := range spots {
				v := url.Values{"place": {web.IDString(s.ID)}}
				if s.Town {
					v.Set("whole", "1")
				}
				if product != 0 {
					v.Set("product", web.IDString(product))
				}
				if values["within"] != "" {
					v.Set("within", values["within"])
				}
				d.Choices = append(d.Choices, choice{s.Label, s.Detail, storeLink(v)})
			}
		}
	case values["town"] != "":
		t := domain.Town{Name: values["town"], Region: values["region"], Country: values["country"]}
		d.Listed = x.InTown(t, product)
		if len(d.Listed) == 0 {
			return store.ErrNotFound
		}
		// The name comes from the records, not from the address.
		t.Name = d.Listed[0].Town
		d.Town = t.Name
		title = "Shops in " + t.Name
		d.Description = fmt.Sprintf("Shops that sell %s in %s, with address and opening hours: %s.", h.name, t.Name, names(d.Listed))
		if d.Canonical != "" {
			d.Canonical = x.Settings.Address + townLink(t)
		}
		d.NoIndex = product != 0
		d.LD = listLD(x.Settings.Address, title, d.Listed)
		d.Listed, d.Pager = web.Paginate(c, d.Listed, 20)
	}
	d.Asked = values["q"] != "" || place != 0 || values["near"] != ""
	d.NoIndex = d.NoIndex || d.Asked || product != 0 || values["within"] != ""
	if spot.Label != "" {
		all := x.Nearest(spot.Point, product)
		if !robot(c.R.UserAgent()) && c.Query("page") == "" {
			h.svc.Count(x, spot, all)
		}
		d.Near = spot.Label
		title = "Shops near " + spot.Label
		hits := all
		if d.Radius > 0 {
			hits = x.Within(all, d.Radius)
		}
		if len(hits) == 0 {
			d.Far = all[:min(3, len(all))]
		}
		d.Hits, d.Pager = web.Paginate(c, hits, 20)
		d.Pager.Total = len(hits)
	} else if values["q"] != "" && len(d.Choices) == 0 {
		title = "Search for " + values["q"]
		d.Listed, d.Pager = web.Paginate(c, x.ByText(values["q"], product), 20)
	}
	return c.Render("stores", title, d)
}

func names(list []domain.Entry) string {
	out := []string{}
	for _, e := range list {
		if len(out) == 5 {
			out = append(out, "and more")
			break
		}
		out = append(out, e.Name)
	}
	return strings.Join(out, ", ")
}

func robot(agent string) bool {
	agent = strings.ToLower(agent)
	for _, x := range []string{"bot", "crawl", "spider", "slurp"} {
		if strings.Contains(agent, x) {
			return true
		}
	}
	return false
}

type object = map[string]any

// shopLD describes a shop with the words of schema.org.
func shopLD(e domain.Entry, link string) object {
	out := object{"@context": "https://schema.org", "@type": "Store", "name": e.Name}
	if e.Online {
		out["@type"] = "OnlineStore"
	} else {
		a := object{"@type": "PostalAddress", "streetAddress": e.Street, "addressLocality": e.Town}
		for k, v := range map[string]string{"postalCode": e.Postcode, "addressRegion": e.Region, "addressCountry": e.Country} {
			if v != "" {
				a[k] = v
			}
		}
		out["address"] = a
	}
	if e.HasPoint {
		out["geo"] = object{"@type": "GeoCoordinates", "latitude": e.At.Lat, "longitude": e.At.Lon}
	}
	if e.Phone != "" {
		out["telephone"] = e.Phone
	}
	if e.Web != "" {
		out["url"] = e.Web
	}
	if hours := e.SearchHours(); len(hours) > 0 {
		out["openingHours"] = hours
	}
	if link != "" {
		out["mainEntityOfPage"] = link
	}
	return out
}

func listLD(base, name string, list []domain.Entry) any {
	if base == "" {
		return nil
	}
	items := []object{}
	for i, e := range list {
		items = append(items, object{"@type": "ListItem", "position": i + 1, "name": e.Name, "url": fmt.Sprintf("%s/stores/%d", base, e.ID)})
	}
	return object{"@context": "https://schema.org", "@type": "ItemList", "name": name, "itemListElement": items}
}

func (h *handler) storePage(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	x, p, err := h.site(c, fmt.Sprintf("/stores/%d", id), "")
	if err != nil {
		return err
	}
	e, ok := x.Shop(id)
	if !ok {
		return store.ErrNotFound
	}
	d := struct {
		public
		E        domain.Entry
		Products []string
		Near     []domain.Hit
		TownLink string
	}{public: p, E: e}
	for _, p := range x.Products {
		if e.Sells(p.ID) {
			d.Products = append(d.Products, p.Name)
		}
	}
	title := e.Name
	if e.Online {
		d.Description = fmt.Sprintf("%s sells %s online.", e.Name, h.name)
	} else {
		title += ", " + e.Town
		d.Description = fmt.Sprintf("%s, %s. Address, opening hours and products.", e.Name, e.Address())
		d.TownLink = townLink(domain.Town{Name: e.Town, Region: e.Region, Country: e.Country})
	}
	if e.Located {
		for _, n := range x.Nearest(e.At, 0) {
			if n.ID != id && len(d.Near) < 4 {
				d.Near = append(d.Near, n)
			}
		}
	}
	d.LD = shopLD(e, d.Canonical)
	return c.Render("store", title, d)
}

type region struct {
	Name  string
	Towns []townItem
}

type townItem struct {
	domain.Town
	Link string
}

func (h *handler) towns(c *web.Ctx) error {
	x, p, err := h.site(c, "/towns", "All towns with shops that sell "+h.name+".")
	if err != nil {
		return err
	}
	d := struct {
		public
		Regions []region
		Online  []domain.Shop
	}{public: p, Online: x.Online}
	for _, t := range x.Towns() {
		name := strings.TrimPrefix(t.Region+", "+t.Country, ", ")
		name = strings.TrimSuffix(name, ", ")
		if n := len(d.Regions); n == 0 || d.Regions[n-1].Name != name {
			d.Regions = append(d.Regions, region{Name: name})
		}
		last := &d.Regions[len(d.Regions)-1]
		last.Towns = append(last.Towns, townItem{t, townLink(t)})
	}
	return c.Render("towns", "All towns", d)
}

func (h *handler) privacy(c *web.Ctx) error {
	_, p, err := h.site(c, "/privacy", "What this website stores about its visitors.")
	if err != nil {
		return err
	}
	return c.Render("privacy", "Privacy", struct{ public }{p})
}

func (h *handler) origin(c *web.Ctx, x *domain.Index) string {
	if x.Settings.Address != "" {
		return x.Settings.Address
	}
	if c.R.TLS != nil {
		return "https://" + c.R.Host
	}
	return "http://" + c.R.Host
}

func (h *handler) sitemap(c *web.Ctx) error {
	x, _, err := h.site(c, "", "")
	if err != nil {
		return err
	}
	type entry struct {
		Loc string `xml:"loc"`
		Mod string `xml:"lastmod,omitempty"`
	}
	base := h.origin(c, x)
	list := []entry{{Loc: base + "/"}, {Loc: base + "/stores"}, {Loc: base + "/towns"}}
	for _, t := range x.Towns() {
		list = append(list, entry{Loc: base + townLink(t)})
	}
	for _, e := range x.Shops {
		list = append(list, entry{fmt.Sprintf("%s/stores/%d", base, e.ID), string(domain.DayOf(e.UpdatedAt))})
	}
	for _, o := range x.Online {
		list = append(list, entry{fmt.Sprintf("%s/stores/%d", base, o.ID), string(domain.DayOf(o.UpdatedAt))})
	}
	if len(list) > 50000 { // the limit of the sitemap protocol
		list = list[:50000]
	}
	raw, err := xml.Marshal(struct {
		XMLName xml.Name `xml:"http://www.sitemaps.org/schemas/sitemap/0.9 urlset"`
		URL     []entry  `xml:"url"`
	}{URL: list})
	if err != nil {
		return err
	}
	c.W.Header().Set("Content-Type", "application/xml; charset=utf-8")
	c.W.WriteHeader(http.StatusOK)
	_, err = c.W.Write(append([]byte(xml.Header), raw...))
	return err
}

func (h *handler) robots(c *web.Ctx) error {
	x, _, err := h.site(c, "", "")
	if err != nil {
		return err
	}
	c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
	c.W.WriteHeader(http.StatusOK)
	_, err = fmt.Fprintf(c.W, "User-agent: *\nDisallow: /login\nDisallow: /dashboard\nDisallow: /suggest\n\nSitemap: %s/sitemap.xml\n", h.origin(c, x))
	return err
}

// limiter allows a number of messages from one address in an hour. It keeps
// the addresses in memory only.
type limiter struct {
	mu   sync.Mutex
	seen map[string][]time.Time
}

const perHour = 10

func (l *limiter) allow(remote string, now time.Time) bool {
	ip, _, err := net.SplitHostPort(remote)
	if err != nil {
		ip = remote
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, list := range l.seen {
		for len(list) > 0 && now.Sub(list[0]) > time.Hour {
			list = list[1:]
		}
		if l.seen[k] = list; len(list) == 0 {
			delete(l.seen, k)
		}
	}
	if len(l.seen[ip]) >= perHour {
		return false
	}
	l.seen[ip] = append(l.seen[ip], now)
	return true
}

type suggestPage struct {
	public
	F     *web.Form
	Kinds []web.Option
	Shop  string
	Sent  bool
}

func (h *handler) suggestPage(c *web.Ctx, f *web.Form) error {
	x, p, err := h.site(c, "/suggest", "Tell us about a missing shop or a wrong entry.")
	if err != nil {
		return err
	}
	p.NoIndex = true
	d := suggestPage{public: p, F: f, Kinds: options(domain.Kinds), Sent: c.Query("sent") == "1"}
	if id := f.ID("shop", "Shop", false); id != 0 {
		if e, ok := x.Shop(id); ok {
			d.Shop = strings.TrimSuffix(e.Name+", "+e.Address(), ", ")
		} else {
			f.Values.Del("shop")
		}
	}
	if !f.OK() {
		return c.RenderInvalid("suggest", "Send us a message", d)
	}
	return c.Render("suggest", "Send us a message", d)
}

func (h *handler) suggest(c *web.Ctx) error {
	kind := ""
	if c.Query("shop") != "" {
		kind = domain.Kinds[2]
	}
	return h.suggestPage(c, web.NewForm(map[string]string{"shop": c.Query("shop"), "kind": kind}))
}

func (h *handler) suggestSend(c *web.Ctx) error {
	f := c.Form()
	m := domain.Message{
		Kind:   f.Choice("kind", "What is it about", options(domain.Kinds), true),
		ShopID: f.ID("shop", "Shop", false),
		Text:   f.Text("text", "Message", 1000, true),
		Email:  f.Text("email", "E-mail", 200, false),
	}
	if f.OK() {
		// People do not see this field; programs that fill every field do.
		if f.Get("homepage") != "" {
			return c.Redirect("/suggest?sent=1", "", "")
		}
		if c.User.ID == 0 && !h.limit.allow(c.R.RemoteAddr, time.Now()) {
			f.Fail("", "Too many messages came from your connection. Please try again in an hour.")
			return h.suggestPage(c, f)
		}
		err := h.svc.Send(m)
		if err == nil {
			return c.Redirect("/suggest?sent=1", "", "")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.suggestPage(c, f)
}
