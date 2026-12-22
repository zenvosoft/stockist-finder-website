// Package handlers connects HTTP routes to the shop finder.
package handlers

import (
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/stockist-finder-website/internal/domain"
	"zenvosoft.com/stockist-finder-website/internal/platform/auth"
	"zenvosoft.com/stockist-finder-website/internal/platform/fault"
	"zenvosoft.com/stockist-finder-website/internal/platform/store"
	"zenvosoft.com/stockist-finder-website/internal/platform/web"
)

type handler struct {
	svc   *domain.Service
	name  string // of the website
	limit limiter
}

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service, name string) {
	h := &handler{svc: svc, name: name, limit: limiter{seen: map[string][]time.Time{}}}

	// The website. Nobody signs in here.
	app.Public("GET /stores", h.stores)
	app.Public("GET /stores/{id}", h.storePage)
	app.Public("GET /towns", h.towns)
	app.Public("GET /suggest", h.suggest)
	app.Public("POST /suggest", h.suggestSend)
	app.Public("GET /privacy", h.privacy)
	app.Public("GET /sitemap.xml", h.sitemap)
	app.Public("GET /robots.txt", h.robots)

	// The back office.
	app.Page("GET /dashboard", auth.Viewer, h.home)
	app.Page("GET /shops", auth.Viewer, h.shopList)
	app.Page("GET /shops.csv", auth.Viewer, h.shopCSV)
	app.Page("GET /shops/new", auth.Operator, h.shopNew)
	app.Page("POST /shops/new", auth.Operator, h.shopSave)
	app.Page("GET /shops/import", auth.Operator, h.importForm("shops"))
	app.Page("POST /shops/import", auth.Operator, h.importFile("shops"))
	app.Page("GET /shops/{id}", auth.Viewer, h.shopShow)
	app.Page("GET /shops/{id}/edit", auth.Operator, h.shopEdit)
	app.Page("POST /shops/{id}/edit", auth.Operator, h.shopSave)
	app.Page("POST /shops/{id}/confirm", auth.Operator, h.shopConfirm)
	app.Page("POST /shops/{id}/erase", auth.Supervisor, h.shopErase)
	app.Page("GET /messages", auth.Operator, h.messageList)
	app.Page("GET /messages/{id}", auth.Operator, h.messageShow)
	app.Page("POST /messages/{id}/settle", auth.Operator, h.messageSettle)
	app.Page("POST /messages/{id}/erase", auth.Operator, h.messageErase)
	app.Page("GET /demand", auth.Viewer, h.demand)
	app.Page("GET /demand.csv", auth.Viewer, h.demandCSV)
	app.Page("GET /products", auth.Viewer, h.productList)
	app.Page("GET /products/new", auth.Supervisor, h.productForm)
	app.Page("POST /products/new", auth.Supervisor, h.productSave)
	app.Page("GET /products/{id}/edit", auth.Supervisor, h.productForm)
	app.Page("POST /products/{id}/edit", auth.Supervisor, h.productSave)
	app.Page("GET /places", auth.Viewer, h.placeList)
	app.Page("GET /places.csv", auth.Viewer, h.placeCSV)
	app.Page("GET /places/new", auth.Operator, h.placeForm)
	app.Page("POST /places/new", auth.Operator, h.placeSave)
	app.Page("GET /places/import", auth.Operator, h.importForm("places"))
	app.Page("POST /places/import", auth.Operator, h.importFile("places"))
	app.Page("GET /places/{id}/edit", auth.Operator, h.placeForm)
	app.Page("POST /places/{id}/edit", auth.Operator, h.placeSave)
	app.Page("POST /places/{id}/delete", auth.Operator, h.placeDelete)
	app.Page("GET /settings", auth.Supervisor, h.settings)
	app.Page("POST /settings", auth.Supervisor, h.settingsSave)

	app.API("GET /api/v1/shops", auth.Viewer, h.apiShops)
	app.API("GET /api/v1/nearest", auth.Viewer, h.apiNearest)
	app.API("POST /api/v1/shops", auth.Operator, h.apiImport)
}

// formFault turns the errors of a small form into one message.
func formFault(f *web.Form) error {
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	sort.Strings(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

func options(list []string) (out []web.Option) {
	for _, x := range list {
		out = append(out, web.Option{Value: x, Label: x})
	}
	return out
}

// optionalID returns the id in the path, or zero on a page for a new record.
func optionalID(c *web.Ctx) (int64, error) {
	if c.R.PathValue("id") == "" {
		return 0, nil
	}
	return c.PathID()
}

func (h *handler) home(c *web.Ctx) error {
	d, err := h.svc.Home()
	if err != nil {
		return err
	}
	return c.Render("work", "Overview", d)
}

var problems = []web.Option{{Value: domain.NoPosition, Label: "No exact position"}, {Value: domain.NotChecked, Label: "To be confirmed"}, {Value: domain.NoProducts, Label: "No products"}}

func (h *handler) shopList(c *web.Ctx) error {
	list, err := h.svc.Shops(c.Query("q"), c.Query("status"), c.Query("problem"))
	if err != nil {
		return err
	}
	rows, pager := web.Paginate(c, list, 50)
	return c.Render("shops", "Shops", struct {
		F                *web.Form
		States, Problems []web.Option
		Rows             []domain.ShopRow
		Pager            web.Pager
	}{web.NewForm(map[string]string{"q": c.Query("q"), "status": c.Query("status"), "problem": c.Query("problem")}), options(domain.States), problems, rows, pager})
}

// shopCSV has the columns of the import, so that it can be edited and loaded
// again.
func (h *handler) shopCSV(c *web.Ctx) error {
	list, err := h.svc.Shops("", "", "")
	if err != nil {
		return err
	}
	products, err := h.svc.Products()
	if err != nil {
		return err
	}
	codes := map[int64]string{}
	for _, p := range products {
		codes[p.ID] = p.Code
	}
	var rows [][]string
	for _, x := range list {
		lat, lon, online, sells := "", "", "no", []string{}
		if x.HasPoint {
			lat, lon = web.FormatFloat(x.Lat), web.FormatFloat(x.Lon)
		}
		if x.Online {
			online = "yes"
		}
		for _, id := range x.Products {
			sells = append(sells, codes[id])
		}
		rows = append(rows, []string{x.Code, x.Name, x.Street, x.Postcode, x.Town, x.Region, x.Country, x.Phone, x.Web, strings.ReplaceAll(x.Hours, "\n", " / "), x.Note, lat, lon, strings.Join(sells, " "), online, x.Status, string(x.Verified)})
	}
	return c.CSV("shops.csv", domain.ShopColumns, rows)
}

type shopForm struct {
	F        *web.Form
	ID       int64
	States   []web.Option
	Products []web.Option // names p1, p2, … of the check boxes
}

func (h *handler) newShopForm(f *web.Form, id int64) (d shopForm, err error) {
	d = shopForm{F: f, ID: id, States: options(domain.States)}
	list, err := h.svc.Products()
	for _, p := range list {
		if p.Active || f.Bool(fmt.Sprintf("p%d", p.ID)) {
			d.Products = append(d.Products, web.Option{Value: fmt.Sprintf("p%d", p.ID), Label: p.Name})
		}
	}
	return d, err
}

func (h *handler) shopNew(c *web.Ctx) error {
	d, err := h.newShopForm(web.NewForm(map[string]string{"status": domain.Draft, "verified": string(domain.Today())}), 0)
	if err != nil {
		return err
	}
	return c.Render("shop_form", "New shop", d)
}

func (h *handler) shopEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	x, err := h.svc.ShopDetail(id)
	if err != nil {
		return err
	}
	v := map[string]string{"code": x.Code, "name": x.Name, "online": web.Checked(x.Online), "street": x.Street, "postcode": x.Postcode, "town": x.Town, "region": x.Region, "country": x.Country, "phone": x.Phone, "web": x.Web, "hours": x.Hours, "note": x.Note, "status": x.Status, "verified": string(x.Verified)}
	if x.HasPoint {
		v["lat"], v["lon"] = web.FormatFloat(x.Lat), web.FormatFloat(x.Lon)
	}
	for _, id := range x.Products {
		v[fmt.Sprintf("p%d", id)] = "on"
	}
	d, err := h.newShopForm(web.NewForm(v), id)
	if err != nil {
		return err
	}
	return c.Render("shop_form", "Edit shop", d)
}

func (h *handler) shopSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	x := domain.Shop{
		Meta:     store.Meta{ID: id},
		Code:     f.Text("code", "Code", 20, true),
		Name:     f.Text("name", "Name", 120, true),
		Online:   f.Bool("online"),
		Street:   f.Text("street", "Street", 120, false),
		Postcode: f.Text("postcode", "Postcode", 20, false),
		Town:     f.Text("town", "Town", 100, false),
		Region:   f.Text("region", "Region", 100, false),
		Country:  f.Text("country", "Country", 2, false),
		Phone:    f.Text("phone", "Phone", 40, false),
		Web:      f.Text("web", "Web address", 300, false),
		Hours:    f.Text("hours", "Opening hours", 1000, false),
		Note:     f.Text("note", "Note", 300, false),
		Status:   f.Choice("status", "State", options(domain.States), true),
		Verified: domain.DayOf(f.Date("verified", "Confirmed on", false)),
	}
	if x.Point, x.HasPoint, err = domain.ParsePoint(f.Get("lat"), f.Get("lon")); err != nil {
		f.Absorb(err)
	}
	d, err := h.newShopForm(f, id)
	if err != nil {
		return err
	}
	for _, p := range d.Products {
		if f.Bool(p.Value) {
			var n int64
			if _, err := fmt.Sscanf(p.Value, "p%d", &n); err == nil {
				x.Products = append(x.Products, n)
			}
		}
	}
	if f.OK() {
		saved, err := h.svc.SaveShop(c.Actor(), x)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/shops/%d", saved), "ok", "Shop saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("shop_form", "Shop", d)
}

func (h *handler) shopShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.ShopDetail(id)
	if err != nil {
		return err
	}
	return c.Render("shop", v.Code+" "+v.Name, v)
}

func (h *handler) shopConfirm(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.svc.ConfirmShop(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/shops/%d", id), "ok", "Confirmed today.")
}

func (h *handler) shopErase(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.svc.DeleteShop(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect("/shops", "ok", "Shop and its messages erased.")
}

func (h *handler) messageList(c *web.Ctx) error {
	list, err := h.svc.Messages(false)
	if err != nil {
		return err
	}
	x, err := h.svc.Settings()
	if err != nil {
		return err
	}
	rows, pager := web.Paginate(c, list, 50)
	return c.Render("messages", "Messages", struct {
		Rows     []domain.MessageRow
		Pager    web.Pager
		Settings domain.Settings
	}{rows, pager, x})
}

func (h *handler) messageShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	m, err := h.svc.Message(id)
	if err != nil {
		return err
	}
	return c.Render("message", "Message", m)
}

func (h *handler) messageSettle(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	answer := f.Text("answer", "What you did", 500, true)
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.CloseMessage(c.Actor(), id, answer); err != nil {
		return err
	}
	return c.Redirect("/messages", "ok", "Message settled.")
}

func (h *handler) messageErase(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.svc.EraseMessage(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect("/messages", "ok", "Message erased.")
}

const demandMonths = 6

func (h *handler) demand(c *web.Ctx) error {
	list, err := h.svc.Wanted(demandMonths)
	if err != nil {
		return err
	}
	x, err := h.svc.Settings()
	if err != nil {
		return err
	}
	rows, pager := web.Paginate(c, list, 50)
	return c.Render("demand", "Demand", struct {
		Rows     []domain.Demand
		Pager    web.Pager
		Settings domain.Settings
		Months   int
	}{rows, pager, x, demandMonths})
}

func (h *handler) demandCSV(c *web.Ctx) error {
	list, err := h.svc.Wanted(demandMonths)
	if err != nil {
		return err
	}
	var rows [][]string
	for _, d := range list {
		rows = append(rows, []string{d.Place, fmt.Sprint(d.Count), fmt.Sprint(d.Far)})
	}
	return c.CSV("demand.csv", []string{"place", "searches", "without a shop near"}, rows)
}

type recordForm struct {
	F  *web.Form
	ID int64
}

func (h *handler) productList(c *web.Ctx) error {
	list, err := h.svc.Products()
	if err != nil {
		return err
	}
	return c.Render("products", "Products", list)
}

func (h *handler) productForm(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"active": "on"})
	if id != 0 {
		x, err := h.svc.Product(id)
		if err != nil {
			return err
		}
		f = web.NewForm(map[string]string{"code": x.Code, "name": x.Name, "active": web.Checked(x.Active)})
	}
	return c.Render("product_form", "Product", recordForm{f, id})
}

func (h *handler) productSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	x := domain.Product{Meta: store.Meta{ID: id}, Code: f.Text("code", "Code", 20, true), Name: f.Text("name", "Name", 100, true), Active: f.Bool("active")}
	if f.OK() {
		err := h.svc.SaveProduct(c.Actor(), x)
		if err == nil {
			return c.Redirect("/products", "ok", "Product saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("product_form", "Product", recordForm{f, id})
}

func (h *handler) placeList(c *web.Ctx) error {
	list, err := h.svc.Places(c.Query("q"))
	if err != nil {
		return err
	}
	rows, pager := web.Paginate(c, list, 50)
	return c.Render("places", "Places", struct {
		F     *web.Form
		Rows  []domain.Place
		Pager web.Pager
	}{web.NewForm(map[string]string{"q": c.Query("q")}), rows, pager})
}

func (h *handler) placeCSV(c *web.Ctx) error {
	list, err := h.svc.Places("")
	if err != nil {
		return err
	}
	var rows [][]string
	for _, p := range list {
		rows = append(rows, []string{p.Name, web.FormatFloat(p.Lat), web.FormatFloat(p.Lon), p.Postcode, p.Region, p.Country})
	}
	return c.CSV("places.csv", domain.PlaceColumns, rows)
}

func (h *handler) placeForm(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := web.NewForm(nil)
	if id != 0 {
		x, err := h.svc.Place(id)
		if err != nil {
			return err
		}
		f = web.NewForm(map[string]string{"name": x.Name, "postcode": x.Postcode, "region": x.Region, "country": x.Country, "lat": web.FormatFloat(x.Lat), "lon": web.FormatFloat(x.Lon)})
	}
	return c.Render("place_form", "Place", recordForm{f, id})
}

func (h *handler) placeSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	x := domain.Place{
		Meta:     store.Meta{ID: id},
		Name:     f.Text("name", "Name", 120, true),
		Postcode: f.Text("postcode", "Postcode", 20, false),
		Region:   f.Text("region", "Region", 120, false),
		Country:  f.Text("country", "Country", 2, false),
		Point:    domain.Point{Lat: f.Float("lat", "Latitude", -90, 90, true), Lon: f.Float("lon", "Longitude", -180, 180, true)},
	}
	if f.OK() {
		err := h.svc.SavePlace(c.Actor(), x)
		if err == nil {
			return c.Redirect("/places", "ok", "Place saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("place_form", "Place", recordForm{f, id})
}

func (h *handler) placeDelete(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.svc.DeletePlace(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect("/places", "ok", "Place deleted.")
}

func (h *handler) settings(c *web.Ctx) error {
	x, err := h.svc.Settings()
	if err != nil {
		return err
	}
	return c.Render("settings", "Settings", web.NewForm(map[string]string{"address": x.Address, "intro": x.Intro, "source": x.Source, "privacy": x.Privacy, "miles": web.Checked(x.Miles), "radius": web.FormatFloat(x.Radius), "suggest": web.Checked(x.Suggest), "keep_days": fmt.Sprint(x.KeepDays), "verify_days": fmt.Sprint(x.VerifyDays)}))
}

func (h *handler) settingsSave(c *web.Ctx) error {
	f := c.Form()
	x := domain.Settings{
		Address:    f.Text("address", "Address", 200, false),
		Intro:      f.Text("intro", "Text", 1000, false),
		Source:     f.Text("source", "Source", 300, false),
		Privacy:    f.Text("privacy", "Privacy text", 10000, false),
		Miles:      f.Bool("miles"),
		Radius:     f.Float("radius", "Distance", 1, 1000, true),
		Suggest:    f.Bool("suggest"),
		KeepDays:   f.Int("keep_days", "Days to keep messages", 1, 3650, true),
		VerifyDays: f.Int("verify_days", "Days until a shop is confirmed again", 1, 3650, true),
	}
	if f.OK() {
		err := h.svc.SaveSettings(c.Actor(), x)
		if err == nil {
			return c.Redirect("/settings", "ok", "Settings saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("settings", "Settings", f)
}

// importKind describes one of the two CSV imports.
type importKind struct {
	Title, Back string
	Columns     []string
	Places      bool
	run         func(s *domain.Service, actor string, raw []byte) (int, error)
}

var imports = map[string]importKind{
	"shops":  {"Import shops", "/shops", domain.ShopColumns, false, (*domain.Service).ImportShops},
	"places": {"Import places", "/places", domain.PlaceColumns, true, (*domain.Service).ImportPlaces},
}

type importPage struct {
	importKind
	F *web.Form
}

func (h *handler) importForm(kind string) web.Handler {
	return func(c *web.Ctx) error {
		return c.Render("import", imports[kind].Title, importPage{imports[kind], web.NewForm(nil)})
	}
}

func (h *handler) importFile(kind string) web.Handler {
	return func(c *web.Ctx) error {
		k, f := imports[kind], c.Form()
		raw := []byte(f.Get("data"))
		if len(raw) == 0 {
			var err error
			if raw, err = c.Upload("file"); err != nil || len(raw) == 0 {
				f.Fail("data", "Choose a file or paste the lines.")
				return c.RenderInvalid("import", k.Title, importPage{k, f})
			}
		}
		n, err := k.run(h.svc, c.Actor(), raw)
		if err == nil {
			return c.Redirect(k.Back, "ok", fmt.Sprintf("Lines imported: %d.", n))
		}
		if !f.Absorb(err) {
			return err
		}
		return c.RenderInvalid("import", k.Title, importPage{k, f})
	}
}

type apiShop struct {
	ID       int64    `json:"id"`
	Code     string   `json:"code"`
	Name     string   `json:"name"`
	Online   bool     `json:"online"`
	Street   string   `json:"street,omitempty"`
	Postcode string   `json:"postcode,omitempty"`
	Town     string   `json:"town,omitempty"`
	Region   string   `json:"region,omitempty"`
	Country  string   `json:"country,omitempty"`
	Phone    string   `json:"phone,omitempty"`
	Web      string   `json:"web,omitempty"`
	Hours    []string `json:"hours,omitempty"`
	Lat      *float64 `json:"lat,omitempty"`
	Lon      *float64 `json:"lon,omitempty"`
	Approx   bool     `json:"approximate_position"`
	Distance *float64 `json:"distance,omitempty"`
}

func toAPI(e domain.Entry) apiShop {
	out := apiShop{ID: e.ID, Code: e.Code, Name: e.Name, Online: e.Online, Street: e.Street, Postcode: e.Postcode, Town: e.Town, Region: e.Region, Country: e.Country, Phone: e.Phone, Web: e.Web, Hours: e.HourLines(), Approx: e.Approx}
	if e.Located {
		out.Lat, out.Lon = &e.At.Lat, &e.At.Lon
	}
	return out
}

func (h *handler) apiShops(c *web.Ctx) error {
	x, err := h.svc.Site()
	if err != nil {
		return err
	}
	out := []apiShop{}
	for _, e := range x.Shops {
		out = append(out, toAPI(e))
	}
	for _, o := range x.Online {
		out = append(out, toAPI(domain.Entry{Shop: o}))
	}
	return c.JSON(http.StatusOK, out)
}

func (h *handler) apiNearest(c *web.Ctx) error {
	x, err := h.svc.Site()
	if err != nil {
		return err
	}
	var spot domain.Spot
	if near := c.Query("near"); near != "" {
		if spot, err = domain.Position(near); err != nil {
			return err
		}
	} else {
		spots := x.Find(c.Query("q"))
		if len(spots) == 0 {
			return fault.Invalid("q", "There is no place “%s”.", c.Query("q"))
		}
		if len(spots) > 1 {
			names := []string{}
			for _, s := range spots {
				names = append(names, s.Label+" ("+s.Detail+")")
			}
			return fault.Invalid("q", "More than one place fits: %s.", strings.Join(names, ", "))
		}
		spot = spots[0]
	}
	out := []apiShop{}
	for _, hit := range x.Nearest(spot.Point, 0) {
		if len(out) == 20 {
			break
		}
		s, d := toAPI(hit.Entry), x.Settings.Of(hit.Km)
		s.Distance = &d
		out = append(out, s)
	}
	return c.JSON(http.StatusOK, map[string]any{"near": spot.Label, "unit": x.Settings.Unit(), "shops": out})
}

func (h *handler) apiImport(c *web.Ctx) error {
	raw, err := io.ReadAll(c.R.Body)
	if err != nil {
		return err
	}
	n, err := h.svc.ImportShops(c.Actor(), raw)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]int{"lines": n})
}
