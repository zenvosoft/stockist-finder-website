package domain

import (
	"sort"
	"strings"
	"time"

	"zenvosoft.com/stockist-finder-website/internal/platform/audit"
	"zenvosoft.com/stockist-finder-website/internal/platform/store"
)

// Settings returns the settings of the website.
func (s *Service) Settings() (x Settings, err error) {
	err = s.db.View(func(tx *store.Tx) error { x = s.config(tx); return nil })
	return x, err
}

// Products lists all products by name.
func (s *Service) Products() (out []Product, err error) {
	err = s.db.View(func(tx *store.Tx) error { out = s.products.List(tx, nil); return nil })
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, err
}

// Product returns one product.
func (s *Service) Product(id int64) (x Product, err error) {
	err = s.db.View(func(tx *store.Tx) error { x, err = s.products.Get(tx, id); return err })
	return x, err
}

// Problems of a shop in the back office.
const (
	NoPosition = "position"
	NotChecked = "check"
	NoProducts = "products"
)

// ShopRow is a shop in the back office.
type ShopRow struct {
	Shop
	Approx  bool // only the position of the postcode is known
	Lost    bool // no position at all, so the search cannot find it
	Overdue bool // not confirmed for too long
}

// Shops lists shops by code.
func (s *Service) Shops(q, status, problem string) (out []ShopRow, err error) {
	x, err := s.Site()
	if err != nil {
		return nil, err
	}
	limit := DayOf(time.Now().AddDate(0, 0, -int(x.Settings.VerifyDays)))
	err = s.db.View(func(tx *store.Tx) error {
		// Drafts are located in the same way as live shops.
		all := &Index{places: x.places}
		all.locate(s.shops.List(tx, nil))
		rows := make([]ShopRow, 0, len(all.Shops)+len(all.Online))
		for _, e := range all.Shops {
			rows = append(rows, ShopRow{Shop: e.Shop, Approx: e.Approx, Lost: !e.Located})
		}
		for _, o := range all.Online {
			rows = append(rows, ShopRow{Shop: o})
		}
		key := strings.ToLower(q)
		for _, r := range rows {
			r.Overdue = r.Status == Live && r.Verified < limit
			switch problem {
			case NoPosition:
				if !r.Lost && !r.Approx {
					continue
				}
			case NotChecked:
				if !r.Overdue {
					continue
				}
			case NoProducts:
				if len(r.Products) > 0 {
					continue
				}
			}
			if (status == "" || r.Status == status) && strings.Contains(strings.ToLower(r.Code+"\n"+r.Name+"\n"+r.Town+"\n"+r.Postcode), key) {
				out = append(out, r)
			}
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out, err
}

// ShopView is the page of a shop in the back office.
type ShopView struct {
	ShopRow
	Settings Settings
	Names    []string // products
	Messages []Message
	History  []audit.Entry
}

// ShopDetail loads a shop.
func (s *Service) ShopDetail(id int64) (v ShopView, err error) {
	list, err := s.Shops("", "", "")
	if err != nil {
		return v, err
	}
	err = store.ErrNotFound
	for _, r := range list {
		if r.ID == id {
			v.ShopRow, err = r, nil
		}
	}
	if err != nil {
		return v, err
	}
	err = s.db.View(func(tx *store.Tx) error {
		v.Settings = s.config(tx)
		for _, id := range v.Products {
			if p, err := s.products.Get(tx, id); err == nil {
				v.Names = append(v.Names, p.Name)
			}
		}
		v.Messages = s.messages.List(tx, func(m Message) bool { return m.ShopID == id })
		v.History = s.log.For(tx, "shop", id)
		return nil
	})
	return v, err
}

// Places lists places by postcode and name.
func (s *Service) Places(q string) (out []Place, err error) {
	x, err := s.Site()
	if err != nil {
		return nil, err
	}
	key := fold(q)
	for _, p := range x.places {
		if key == "" || strings.HasPrefix(p.code, key) || strings.Contains(p.name, key) {
			out = append(out, p.Place)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Postcode != out[j].Postcode {
			return out[i].Postcode < out[j].Postcode
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// Place returns one place.
func (s *Service) Place(id int64) (x Place, err error) {
	err = s.db.View(func(tx *store.Tx) error { x, err = s.places.Get(tx, id); return err })
	return x, err
}

// MessageRow is a message with its shop.
type MessageRow struct {
	Message
	Shop string
}

// Messages lists messages, open ones first, then the newest.
func (s *Service) Messages(onlyOpen bool) (out []MessageRow, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		for _, m := range s.messages.List(tx, func(m Message) bool { return !onlyOpen || !m.Done }) {
			r := MessageRow{Message: m}
			if o, err := s.shops.Get(tx, m.ShopID); err == nil {
				r.Shop = o.Code + " " + o.Name + ", " + o.Town
			}
			out = append(out, r)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].Done != out[j].Done {
			return !out[i].Done
		}
		return out[i].ID > out[j].ID
	})
	return out, err
}

// Message loads one message.
func (s *Service) Message(id int64) (r MessageRow, err error) {
	list, err := s.Messages(false)
	if err != nil {
		return r, err
	}
	for _, m := range list {
		if m.ID == id {
			return m, nil
		}
	}
	return r, store.ErrNotFound
}

// Wanted sums up the searches of the last months by place, those without a
// shop near them first.
func (s *Service) Wanted(months int) (out []Demand, err error) {
	if err := s.StoreCounts(); err != nil {
		return nil, err
	}
	now := time.Now()
	from := time.Date(now.Year(), now.Month(), 1, 12, 0, 0, 0, time.Local).AddDate(0, 1-months, 0).Format("2006-01")
	by := map[string]*Demand{}
	err = s.db.View(func(tx *store.Tx) error {
		for _, d := range s.demand.List(tx, func(d Demand) bool { return d.Month >= from }) {
			if by[d.Place] == nil {
				by[d.Place] = &Demand{Place: d.Place}
			}
			by[d.Place].Count += d.Count
			by[d.Place].Far += d.Far
		}
		return nil
	})
	for _, d := range by {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Far != b.Far {
			return a.Far > b.Far
		}
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Place < b.Place
	})
	return out, err
}

// Home is the overview of the back office.
type Home struct {
	Settings                                    Settings
	Live, Drafts, Lost, Approx, Overdue, Places int
	Products                                    int
	Messages                                    []MessageRow
	Wanted                                      []Demand
}

// Home collects what needs attention.
func (s *Service) Home() (h Home, err error) {
	list, err := s.Shops("", "", "")
	if err != nil {
		return h, err
	}
	for _, r := range list {
		if r.Status == Draft {
			h.Drafts++
		}
		if r.Status != Live {
			continue
		}
		h.Live++
		if r.Lost {
			h.Lost++
		}
		if r.Approx {
			h.Approx++
		}
		if r.Overdue {
			h.Overdue++
		}
	}
	x, err := s.Site()
	if err != nil {
		return h, err
	}
	h.Settings, h.Places, h.Products = x.Settings, len(x.places), len(x.Products)
	if h.Messages, err = s.Messages(true); err != nil {
		return h, err
	}
	if len(h.Messages) > 10 {
		h.Messages = h.Messages[:10]
	}
	wanted, err := s.Wanted(3)
	for _, d := range wanted {
		if d.Far > 0 && len(h.Wanted) < 10 {
			h.Wanted = append(h.Wanted, d)
		}
	}
	return h, err
}
