package domain

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"net/mail"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"zenvosoft.com/stockist-finder-website/internal/platform/audit"
	"zenvosoft.com/stockist-finder-website/internal/platform/fault"
	"zenvosoft.com/stockist-finder-website/internal/platform/store"
)

// Service holds the tables and the rules.
type Service struct {
	db       *store.DB
	log      *audit.Log
	settings *store.Table[Settings, *Settings]
	products *store.Table[Product, *Product]
	places   *store.Table[Place, *Place]
	shops    *store.Table[Shop, *Shop]
	messages *store.Table[Message, *Message]
	demand   *store.Table[Demand, *Demand]

	mu     sync.Mutex
	cached *Index

	countMu sync.Mutex
	counts  map[string]*Demand // searches that are not stored yet
}

// New registers the tables. Call it before the application runs.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db: db, log: log,
		settings: store.NewTable[Settings](db, "settings"),
		products: store.NewTable[Product](db, "products"),
		places:   store.NewTable[Place](db, "places"),
		shops:    store.NewTable[Shop](db, "shops"),
		messages: store.NewTable[Message](db, "messages"),
		demand:   store.NewTable[Demand](db, "demand"),
		counts:   map[string]*Demand{},
	}
}

func (s *Service) config(tx *store.Tx) Settings {
	if x, ok := s.settings.First(tx, nil); ok {
		return x
	}
	return Settings{Radius: 25, Suggest: true, KeepDays: 180, VerifyDays: 365}
}

// change runs an update and drops the index of the public pages.
func (s *Service) change(do func(tx *store.Tx) error) error {
	if err := s.db.Update(do); err != nil {
		return err
	}
	s.mu.Lock()
	s.cached = nil
	s.mu.Unlock()
	return nil
}

// put adds a record without an ID and replaces one with an ID.
func put[T any, P store.Row[T]](s *Service, tx *store.Tx, table *store.Table[T, P], v *T, actor, entity, detail string) error {
	m, action := P(v).GetMeta(), "created"
	if m.ID == 0 {
		if err := table.Insert(tx, v); err != nil {
			return err
		}
	} else {
		old, err := table.Get(tx, m.ID)
		if err != nil {
			return err
		}
		*m, action = *P(&old).GetMeta(), "changed"
		if err := table.Update(tx, v); err != nil {
			return err
		}
	}
	return s.log.Add(tx, actor, action, entity, P(v).GetMeta().ID, detail)
}

// webAddress accepts only http and https addresses without a path traversal
// into other schemes, because the pages link to them.
func webAddress(v, field string) (string, error) {
	if v == "" {
		return "", nil
	}
	if !strings.Contains(v, "://") {
		v = "https://" + v
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || !strings.Contains(u.Host, ".") && !strings.HasPrefix(u.Host, "localhost") || u.User != nil {
		return "", fault.Invalid(field, "“%s” is not a web address such as https://www.example.com.", v)
	}
	return v, nil
}

// SaveSettings changes the settings of the website.
func (s *Service) SaveSettings(actor string, x Settings) (err error) {
	if x.Address, err = webAddress(x.Address, "address"); err != nil {
		return err
	}
	x.Address = strings.TrimRight(x.Address, "/")
	return s.change(func(tx *store.Tx) error {
		x.Meta = s.config(tx).Meta
		return put(s, tx, s.settings, &x, actor, "settings", fmt.Sprintf("%s, radius %g %s, messages %t for %d days", x.Address, x.Radius, x.Unit(), x.Suggest, x.KeepDays))
	})
}

// SaveProduct adds or changes a product.
func (s *Service) SaveProduct(actor string, x Product) error {
	x.Code = strings.ToUpper(x.Code)
	if strings.ContainsAny(x.Code, " /,;") {
		return fault.Invalid("code", "A code has no spaces, commas or slashes, because the import separates codes with them.")
	}
	return s.change(func(tx *store.Tx) error {
		if _, dup := s.products.First(tx, func(o Product) bool { return o.ID != x.ID && o.Code == x.Code }); dup {
			return fault.Invalid("code", "The code %s is already used.", x.Code)
		}
		return put(s, tx, s.products, &x, actor, "product", fmt.Sprintf("%s %s, active %t", x.Code, x.Name, x.Active))
	})
}

func checkPoint(p Point) error {
	if math.Abs(p.Lat) > 90 || math.Abs(p.Lon) > 180 || math.IsNaN(p.Lat) || math.IsNaN(p.Lon) {
		return fault.Invalid("lat", "The latitude is between -90 and 90 and the longitude between -180 and 180.")
	}
	if p.Lat == 0 && p.Lon == 0 {
		return fault.Invalid("lat", "0, 0 is a point in the Atlantic. Leave both fields empty if you do not know the position.")
	}
	return nil
}

func country(v string) (string, error) {
	v = strings.ToUpper(strings.TrimSpace(v))
	if v != "" && (len(v) != 2 || strings.Trim(v, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "") {
		return "", fault.Invalid("country", "The country is a code of two letters such as DE.")
	}
	return v, nil
}

// known finds shops by code and by address, so that an import does not
// compare every line with every shop.
type known struct {
	codes, addresses map[string]int64
}

func addressKey(x Shop) string {
	if x.Online || x.Street == "" || x.Status == Closed {
		return ""
	}
	return fold(x.Name) + "|" + fold(x.Street) + "|" + fold(x.Town)
}

func (s *Service) known(tx *store.Tx) known {
	k := known{map[string]int64{}, map[string]int64{}}
	for _, x := range s.shops.List(tx, nil) {
		k.codes[x.Code], k.addresses[addressKey(x)] = x.ID, x.ID
	}
	return k
}

func (s *Service) putShop(tx *store.Tx, actor string, x *Shop, k known) (err error) {
	x.Code = strings.ToUpper(x.Code)
	if x.Country, err = country(x.Country); err != nil {
		return err
	}
	if x.Web, err = webAddress(x.Web, "web"); err != nil {
		return err
	}
	if x.HasPoint {
		if err := checkPoint(x.Point); err != nil {
			return err
		}
	}
	lines := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(x.Hours, "\r", "\n"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	x.Hours = strings.Join(lines, "\n")
	if x.Online && x.Web == "" {
		return fault.Invalid("web", "An online shop needs its web address.")
	}
	if !x.Online && x.Status == Live && (x.Town == "" || x.Street == "") {
		return fault.Invalid("town", "A live shop needs a street and a town, or people cannot find it.")
	}
	if x.Verified > Today() {
		return fault.Invalid("verified", "The day of the confirmation is in the future.")
	}
	for _, id := range x.Products {
		if _, err := s.products.Get(tx, id); err != nil {
			return fault.Invalid("products", "Choose products from the list.")
		}
	}
	if id := k.codes[x.Code]; id != 0 && id != x.ID {
		return fault.Invalid("code", "The code %s is already used.", x.Code)
	}
	key := addressKey(*x)
	if id := k.addresses[key]; key != "" && id != 0 && id != x.ID {
		if o, err := s.shops.Get(tx, id); err == nil {
			return fault.Invalid("name", "This shop is already there with the code %s.", o.Code)
		}
	}
	defer func() { k.codes[x.Code], k.addresses[key] = x.ID, x.ID }()
	return put(s, tx, s.shops, x, actor, "shop", fmt.Sprintf("%s, %s, %s, products %d, position %t", x.Code, x.Town, x.Status, len(x.Products), x.HasPoint))
}

// SaveShop adds or changes a shop.
func (s *Service) SaveShop(actor string, x Shop) (int64, error) {
	err := s.change(func(tx *store.Tx) error { return s.putShop(tx, actor, &x, s.known(tx)) })
	return x.ID, err
}

// ConfirmShop records that the entry was checked today.
func (s *Service) ConfirmShop(actor string, id int64) error {
	return s.change(func(tx *store.Tx) error {
		x, err := s.shops.Get(tx, id)
		if err != nil {
			return err
		}
		x.Verified = Today()
		if err := s.shops.Update(tx, &x); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "confirmed", "shop", id, x.Code)
	})
}

// DeleteShop erases a shop and the messages about it, also from the files on
// disk. Closing it keeps the record.
func (s *Service) DeleteShop(actor string, id int64) error {
	err := s.change(func(tx *store.Tx) error {
		x, err := s.shops.Get(tx, id)
		if err != nil {
			return err
		}
		if x.Status == Live {
			return fault.Invalid("", "This shop is live. Close it or make it a draft first.")
		}
		for _, m := range s.messages.List(tx, func(m Message) bool { return m.ShopID == id }) {
			if err := s.messages.Delete(tx, m.ID); err != nil {
				return err
			}
		}
		if err := s.shops.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "erased", "shop", id, x.Code)
	})
	if err != nil {
		return err
	}
	return s.db.Purge()
}

func (s *Service) checkPlace(x *Place) (err error) {
	if x.Country, err = country(x.Country); err != nil {
		return err
	}
	x.Postcode = strings.ToUpper(x.Postcode)
	if x.Name == "" {
		return fault.Invalid("name", "A place needs a name.")
	}
	return checkPoint(x.Point)
}

func placeKey(p Place) string {
	return p.Country + "|" + fold(p.Postcode) + "|" + fold(p.Name) + "|" + fold(p.Region)
}

// SavePlace adds or changes a place.
func (s *Service) SavePlace(actor string, x Place) error {
	if err := s.checkPlace(&x); err != nil {
		return err
	}
	return s.change(func(tx *store.Tx) error {
		if _, dup := s.places.First(tx, func(o Place) bool { return o.ID != x.ID && placeKey(o) == placeKey(x) }); dup {
			return fault.Invalid("name", "%s is already there.", x.Label())
		}
		return put(s, tx, s.places, &x, actor, "place", fmt.Sprintf("%s %s at %g, %g", x.Label(), x.Country, x.Lat, x.Lon))
	})
}

// DeletePlace removes a place from the search.
func (s *Service) DeletePlace(actor string, id int64) error {
	return s.change(func(tx *store.Tx) error {
		x, err := s.places.Get(tx, id)
		if err != nil {
			return err
		}
		if err := s.places.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "deleted", "place", id, x.Label())
	})
}

// Columns of the imports.
var (
	ShopColumns  = []string{"code", "name", "street", "postcode", "town", "region", "country", "phone", "web", "hours", "note", "lat", "lon", "products", "online", "status", "verified"}
	PlaceColumns = []string{"name", "lat", "lon", "postcode", "region", "country"}
)

// table reads a CSV with a header line. Comma, semicolon and tab are accepted.
func table(raw []byte, need, may []string) (out []map[string]string, err error) {
	text := strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(string(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))))
	first, _, _ := strings.Cut(text, "\n")
	r := csv.NewReader(strings.NewReader(text))
	r.TrimLeadingSpace, r.FieldsPerRecord = true, -1
	for _, sep := range ";\t" {
		if strings.Count(first, string(sep)) > strings.Count(first, string(r.Comma)) {
			r.Comma = sep
		}
	}
	if r.Comma == '\t' {
		r.LazyQuotes, r.TrimLeadingSpace = true, false
	}
	head, err := r.Read()
	if err != nil {
		return nil, fault.Invalid("data", "The file is empty.")
	}
	at := map[string]int{}
	if len(head) == 12 && r.Comma == '\t' && len(head[0]) == 2 {
		// The postcode files of GeoNames have no line with names.
		at = map[string]int{"country": 0, "postcode": 1, "name": 2, "region": 3, "lat": 9, "lon": 10}
		r = csv.NewReader(strings.NewReader(text))
		r.Comma, r.LazyQuotes, r.FieldsPerRecord = '\t', true, -1
	} else {
		all := append(append([]string{}, need...), may...)
		for i, x := range head {
			x = strings.ToLower(strings.TrimSpace(x))
			if !has(all, x) {
				return nil, fault.Invalid("data", "The column “%s” is not known. Possible: %s.", x, strings.Join(all, ", "))
			}
			at[x] = i
		}
		for _, x := range need {
			if _, ok := at[x]; !ok {
				return nil, fault.Invalid("data", "The column “%s” is missing in the first line.", x)
			}
		}
	}
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fault.Invalid("data", "Line %d cannot be read: %v.", len(out)+2, err)
		}
		row := map[string]string{}
		for name, i := range at {
			if i < len(rec) {
				row[name] = strings.TrimSpace(rec[i])
			}
		}
		out = append(out, row)
	}
	if len(out) == 0 {
		return nil, fault.Invalid("data", "There is no line below the column names.")
	}
	return out, nil
}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// lines collects the errors of an import.
type lines []string

func (l *lines) add(i int, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := fault.As(err); !ok {
		return err
	}
	*l = append(*l, fmt.Sprintf("Line %d: %v", i+2, err))
	return nil
}

func (l lines) fault() error {
	if len(l) == 0 {
		return nil
	}
	if len(l) > 8 {
		l = append(l[:8:8], fmt.Sprintf("And %d more.", len(l)-8))
	}
	return fault.Invalid("data", "Nothing was imported. %s", strings.Join(l, " "))
}

func degrees(lat, lon string) (p Point, ok bool, err error) {
	if lat == "" && lon == "" {
		return p, false, nil
	}
	a, errA := strconv.ParseFloat(lat, 64)
	b, errB := strconv.ParseFloat(lon, 64)
	if errA != nil || errB != nil {
		return p, false, fault.Invalid("lat", "“%s, %s” is not a position. Enter both numbers in degrees with a decimal point.", lat, lon)
	}
	p = Point{a, b}
	return p, true, checkPoint(p)
}

// ParsePoint reads the two fields of a form.
func ParsePoint(lat, lon string) (Point, bool, error) { return degrees(lat, lon) }

// ImportShops adds and changes shops by code. Empty cells change nothing.
func (s *Service) ImportShops(actor string, raw []byte) (int, error) {
	list, err := table(raw, ShopColumns[:1], ShopColumns[1:])
	if err != nil {
		return 0, err
	}
	return len(list), s.change(func(tx *store.Tx) error {
		var bad lines
		codes := map[string]int64{}
		for _, p := range s.products.List(tx, nil) {
			codes[p.Code] = p.ID
		}
		k := s.known(tx)
		for i, row := range list {
			if err := bad.add(i, s.importShop(tx, actor, row, codes, k)); err != nil {
				return err
			}
		}
		return bad.fault()
	})
}

func (s *Service) importShop(tx *store.Tx, actor string, row map[string]string, codes map[string]int64, k known) error {
	code := strings.ToUpper(row["code"])
	if code == "" || len(code) > 20 {
		return fault.Invalid("", "a code with up to 20 characters is needed.")
	}
	x := Shop{Code: code, Status: Draft}
	if id := k.codes[code]; id != 0 {
		old, err := s.shops.Get(tx, id)
		if err != nil {
			return err
		}
		x = old
	}
	for name, to := range map[string]*string{"name": &x.Name, "street": &x.Street, "postcode": &x.Postcode, "town": &x.Town, "region": &x.Region, "country": &x.Country, "phone": &x.Phone, "web": &x.Web, "note": &x.Note} {
		if v := row[name]; v != "" {
			if len(v) > 300 {
				return fault.Invalid("", "%s is longer than 300 characters.", name)
			}
			*to = v
		}
	}
	if x.Name == "" {
		return fault.Invalid("", "%s is new and needs a name.", code)
	}
	if v := row["hours"]; v != "" {
		x.Hours = strings.ReplaceAll(v, "/", "\n")
	}
	if p, ok, err := degrees(row["lat"], row["lon"]); err != nil {
		return err
	} else if ok {
		x.Point, x.HasPoint = p, true
	}
	if v := row["products"]; v != "" {
		x.Products = nil
		for _, c := range strings.Fields(strings.ToUpper(strings.ReplaceAll(v, "/", " "))) {
			id, ok := codes[c]
			if !ok {
				return fault.Invalid("", "there is no product “%s”.", c)
			}
			x.Products = append(x.Products, id)
		}
	}
	switch strings.ToLower(row["online"]) {
	case "":
	case "yes", "1", "true":
		x.Online = true
	case "no", "0", "false":
		x.Online = false
	default:
		return fault.Invalid("", "online is yes or no.")
	}
	if v := strings.ToLower(row["status"]); v != "" {
		if !has(States, v) {
			return fault.Invalid("", "the status is %s.", strings.Join(States, ", "))
		}
		x.Status = v
	}
	if v := row["verified"]; v != "" {
		if _, err := time.Parse(time.DateOnly, v); err != nil {
			return fault.Invalid("", "“%s” is not a date such as 2026-01-31.", v)
		}
		x.Verified = Day(v)
	}
	return s.putShop(tx, actor, &x, k)
}

// ImportPlaces adds places and corrects the position of known ones.
func (s *Service) ImportPlaces(actor string, raw []byte) (int, error) {
	list, err := table(raw, PlaceColumns[:3], PlaceColumns[3:])
	if err != nil {
		return 0, err
	}
	return len(list), s.change(func(tx *store.Tx) error {
		var bad lines
		known := map[string]Place{}
		for _, p := range s.places.List(tx, nil) {
			known[placeKey(p)] = p
		}
		added, changed := 0, 0
		for i, row := range list {
			x := Place{Country: row["country"], Postcode: short(row["postcode"], 20), Name: short(row["name"], 120), Region: short(row["region"], 120)}
			p, ok, err := degrees(row["lat"], row["lon"])
			if err == nil && !ok {
				err = fault.Invalid("", "the position is missing.")
			}
			x.Point = p
			if err == nil {
				err = s.checkPlace(&x)
			}
			if err != nil {
				if err := bad.add(i, err); err != nil {
					return err
				}
				continue
			}
			if old, ok := known[placeKey(x)]; !ok {
				if err := s.places.Insert(tx, &x); err != nil {
					return err
				}
				known[placeKey(x)] = x
				added++
			} else if old.Point != x.Point {
				old.Point = x.Point
				if err := s.places.Update(tx, &old); err != nil {
					return err
				}
				known[placeKey(x)] = old
				changed++
			}
		}
		if err := bad.fault(); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "imported", "place", 0, fmt.Sprintf("%d new, %d changed", added, changed))
	})
}

func short(v string, max int) string {
	if r := []rune(v); len(r) > max {
		return string(r[:max])
	}
	return v
}

const maxOpen = 500 // messages that nobody has read yet

// Send stores the message of a visitor.
func (s *Service) Send(m Message) error {
	if m.Email != "" {
		if a, err := mail.ParseAddress(m.Email); err != nil || a.Address != m.Email {
			return fault.Invalid("email", "This is not an e-mail address. You can leave the field empty.")
		}
	}
	return s.db.Update(func(tx *store.Tx) error {
		if !s.config(tx).Suggest {
			return fault.Invalid("", "Messages are switched off at the moment.")
		}
		if m.ShopID != 0 {
			if x, err := s.shops.Get(tx, m.ShopID); err != nil || x.Status != Live {
				return fault.Invalid("", "This shop is no longer listed.")
			}
		}
		if s.messages.Count(tx, func(m Message) bool { return !m.Done }) >= maxOpen {
			return fault.Invalid("", "We have too many unread messages at the moment. Please try again later.")
		}
		m.Done, m.By, m.Answer = false, "", ""
		if err := s.messages.Insert(tx, &m); err != nil {
			return err
		}
		return s.log.Add(tx, "website", "received", "message", m.ID, m.Kind)
	})
}

// CloseMessage records what was done about a message.
func (s *Service) CloseMessage(actor string, id int64, answer string) error {
	return s.db.Update(func(tx *store.Tx) error {
		m, err := s.messages.Get(tx, id)
		if err != nil {
			return err
		}
		if m.Done {
			return fault.Invalid("", "This message is already settled.")
		}
		m.Done, m.By, m.Answer = true, actor, answer
		if err := s.messages.Update(tx, &m); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "settled", "message", id, "")
	})
}

// EraseMessage removes a message, also from the files on disk.
func (s *Service) EraseMessage(actor string, id int64) error {
	return s.erase(actor, func(m Message) bool { return m.ID == id }, true)
}

func (s *Service) erase(actor string, which func(Message) bool, must bool) error {
	n := 0
	err := s.db.Update(func(tx *store.Tx) error {
		n = 0
		for _, m := range s.messages.List(tx, which) {
			if err := s.messages.Delete(tx, m.ID); err != nil {
				return err
			}
			if err := s.log.Add(tx, actor, "erased", "message", m.ID, ""); err != nil {
				return err
			}
			n++
		}
		if n == 0 && must {
			return store.ErrNotFound
		}
		return nil
	})
	if err != nil || n == 0 {
		return err
	}
	return s.db.Purge()
}

// EraseOld removes messages before the time in the settings ends. It runs every
// hour, so it takes the messages that would become too old in the next one.
func (s *Service) EraseOld(now time.Time) error {
	x, err := s.Settings()
	if err != nil {
		return err
	}
	limit := now.AddDate(0, 0, -int(x.KeepDays)).Add(time.Hour)
	return s.erase("system", func(m Message) bool { return m.CreatedAt.Before(limit) }, false)
}

// Work stores the search counts every minute and erases old messages every
// hour, until ctx ends.
func (s *Service) Work(ctx context.Context, report func(error)) {
	count, clean := time.NewTicker(time.Minute), time.NewTicker(time.Hour)
	defer count.Stop()
	defer clean.Stop()
	report(s.EraseOld(time.Now()))
	for {
		select {
		case <-ctx.Done():
			return
		case <-count.C:
			report(s.StoreCounts())
		case <-clean.C:
			report(s.EraseOld(time.Now()))
		}
	}
}

// count remembers a search in memory. Only names from the list of places are
// counted, never the text that a visitor typed.
func (s *Service) count(place string, far bool) {
	month := time.Now().Format("2006-01")
	s.countMu.Lock()
	defer s.countMu.Unlock()
	key := month + place
	d := s.counts[key]
	if d == nil {
		d = &Demand{Month: month, Place: place}
		s.counts[key] = d
	}
	d.Count++
	if far {
		d.Far++
	}
}

// StoreCounts adds the counted searches to the database.
func (s *Service) StoreCounts() error {
	s.countMu.Lock()
	fresh := s.counts
	s.counts = map[string]*Demand{}
	s.countMu.Unlock()
	if len(fresh) == 0 {
		return nil
	}
	return s.db.Update(func(tx *store.Tx) error {
		for _, d := range s.demand.List(tx, nil) {
			if add := fresh[d.Month+d.Place]; add != nil {
				d.Count, d.Far = d.Count+add.Count, d.Far+add.Far
				if err := s.demand.Update(tx, &d); err != nil {
					return err
				}
				delete(fresh, d.Month+d.Place)
			}
		}
		keys := make([]string, 0, len(fresh))
		for k := range fresh {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if err := s.demand.Insert(tx, fresh[k]); err != nil {
				return err
			}
		}
		return nil
	})
}
