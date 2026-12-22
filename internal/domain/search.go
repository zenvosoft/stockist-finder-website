package domain

import (
	"math"
	"sort"
	"strconv"
	"strings"

	"zenvosoft.com/stockist-finder-website/internal/platform/fault"
	"zenvosoft.com/stockist-finder-website/internal/platform/store"
)

// Spot is a point of the search: a town, a postcode or a position.
type Spot struct {
	ID     int64 // first place of the group
	Town   bool  // all postcodes of a town together
	Label  string
	Detail string // region and country
	Point
}

// Entry is a live shop with its position.
type Entry struct {
	Shop
	At      Point
	Located bool
	Approx  bool // position of the postcode, not of the shop
}

// Hit is a shop in a result.
type Hit struct {
	Entry
	Km float64
}

type indexed struct {
	Place
	code, name string // folded
}

// Index is what the public pages need. It is built once after each change, so
// that a visitor does not wait for the database.
type Index struct {
	Settings Settings
	Products []Product // active, by name
	Shops    []Entry   // live shops by town and name
	Online   []Shop
	places   []indexed
	byID     map[int64]int
}

// Site returns the index for the public pages.
func (s *Service) Site() (*Index, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached != nil {
		return s.cached, nil
	}
	x := &Index{byID: map[int64]int{}}
	err := s.db.View(func(tx *store.Tx) error {
		x.Settings = s.config(tx)
		x.Products = s.products.List(tx, func(p Product) bool { return p.Active })
		for _, p := range s.places.List(tx, nil) {
			x.byID[p.ID] = len(x.places)
			x.places = append(x.places, indexed{p, fold(p.Postcode), fold(p.Name)})
		}
		x.locate(s.shops.List(tx, func(o Shop) bool { return o.Status == Live }))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(x.Products, func(i, j int) bool { return x.Products[i].Name < x.Products[j].Name })
	s.cached = x
	return x, nil
}

// locate adds the shops. A shop without a position gets the one of its
// postcode, and of its town if the postcode is not known.
func (x *Index) locate(shops []Shop) {
	codes, towns := map[string][]Point{}, map[string][]Point{}
	for _, p := range x.places {
		if p.code != "" {
			codes[p.Country+"|"+p.code] = append(codes[p.Country+"|"+p.code], p.Point)
		}
		towns[p.Country+"|"+p.name] = append(towns[p.Country+"|"+p.name], p.Point)
	}
	for _, o := range shops {
		if o.Online {
			x.Online = append(x.Online, o)
			continue
		}
		e := Entry{Shop: o, At: o.Point, Located: o.HasPoint}
		if !e.Located {
			list := codes[o.Country+"|"+fold(o.Postcode)]
			if len(list) == 0 {
				list = towns[o.Country+"|"+fold(o.Town)]
			}
			if len(list) > 0 {
				e.At, e.Located, e.Approx = centre(list), true, true
			}
		}
		x.Shops = append(x.Shops, e)
	}
	sort.Slice(x.Shops, func(i, j int) bool {
		a, b := x.Shops[i], x.Shops[j]
		if a.Town != b.Town {
			return fold(a.Town) < fold(b.Town)
		}
		return fold(a.Name) < fold(b.Name)
	})
	sort.Slice(x.Online, func(i, j int) bool { return fold(x.Online[i].Name) < fold(x.Online[j].Name) })
}

// centre is the middle of some points. It adds them as vectors, so that it
// also works on both sides of the date line.
func centre(list []Point) Point {
	const rad = math.Pi / 180
	var x, y, z float64
	for _, p := range list {
		x += math.Cos(p.Lat*rad) * math.Cos(p.Lon*rad)
		y += math.Cos(p.Lat*rad) * math.Sin(p.Lon*rad)
		z += math.Sin(p.Lat * rad)
	}
	return Point{math.Atan2(z, math.Hypot(x, y)) / rad, math.Atan2(y, x) / rad}
}

func (x *Index) group(list []indexed, town bool) Spot {
	points := make([]Point, len(list))
	for i, p := range list {
		points[i] = p.Point
	}
	out := Spot{ID: list[0].ID, Town: town, Label: list[0].Label(), Point: centre(points)}
	if town {
		out.Label = list[0].Name
	}
	out.Detail = list[0].Region
	if list[0].Country != "" {
		out.Detail = strings.TrimPrefix(out.Detail+", "+list[0].Country, ", ")
	}
	return out
}

func sameTown(a, b indexed) bool {
	return a.name == b.name && a.Region == b.Region && a.Country == b.Country
}

// Find returns the places that fit what a visitor typed: a postcode, a town,
// or both. Exact names win over the beginning of a name.
func (x *Index) Find(q string) []Spot {
	key := fold(q)
	if key == "" {
		return nil
	}
	var codes, towns, both, starts []indexed
	for _, p := range x.places {
		switch {
		case p.code != "" && p.code == key:
			codes = append(codes, p)
		case p.name == key:
			towns = append(towns, p)
		case p.code != "" && p.code+p.name == key:
			both = append(both, p)
		case len(key) >= 3 && (strings.HasPrefix(p.name, key) || (key[0] <= '9' && strings.HasPrefix(p.code, key))):
			starts = append(starts, p)
		}
	}
	switch {
	case len(both) > 0:
		return x.gather(both, false)
	case len(codes) > 0:
		// Several places can share a postcode; one country is one answer.
		var out []Spot
		byCountry := map[string][]indexed{}
		var order []string
		for _, p := range codes {
			if byCountry[p.Country] == nil {
				order = append(order, p.Country)
			}
			byCountry[p.Country] = append(byCountry[p.Country], p)
		}
		for _, c := range order {
			out = append(out, x.group(byCountry[c], false))
		}
		return out
	case len(towns) > 0:
		return x.gather(towns, true)
	}
	return x.gather(starts, true)
}

const maxSpots = 12

func (x *Index) gather(list []indexed, town bool) (out []Spot) {
	groups := [][]indexed{}
	at := map[string]int{}
	for _, p := range list {
		key := p.name + "|" + p.Region + "|" + p.Country
		if !town {
			key = p.code + "|" + key
		}
		i, ok := at[key]
		if !ok {
			i = len(groups)
			at[key] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], p)
	}
	for _, g := range groups {
		out = append(out, x.group(g, town))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	if len(out) > maxSpots {
		out = out[:maxSpots]
	}
	return out
}

// Spot returns the point of a link in the list of places.
func (x *Index) Spot(id int64, town bool) (Spot, bool) {
	i, ok := x.byID[id]
	if !ok {
		return Spot{}, false
	}
	list := []indexed{x.places[i]}
	if town {
		list = nil
		for _, p := range x.places {
			if sameTown(p, x.places[i]) {
				list = append(list, p)
			}
		}
	}
	return x.group(list, town), true
}

// Position reads "52.52,13.41" from the button of the browser. It keeps two
// decimals, about one kilometre: more is not needed to find a shop.
func Position(v string) (Spot, error) {
	a, b, _ := strings.Cut(v, ",")
	p, ok, err := degrees(strings.TrimSpace(a), strings.TrimSpace(b))
	if err != nil || !ok {
		return Spot{}, fault.Invalid("near", "This position cannot be read. Type a town or a postcode.")
	}
	return Spot{Label: "your position", Point: Point{math.Round(p.Lat*100) / 100, math.Round(p.Lon*100) / 100}}, nil
}

// Nearest lists all shops with a position by distance.
func (x *Index) Nearest(from Point, product int64) (out []Hit) {
	for _, e := range x.Shops {
		if e.Located && e.Sells(product) {
			out = append(out, Hit{e, Distance(from, e.At)})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Km < out[j].Km })
	return out
}

// Within cuts a sorted list at a distance in the unit of the site.
func (x *Index) Within(list []Hit, radius float64) []Hit {
	n := sort.Search(len(list), func(i int) bool { return x.Settings.Of(list[i].Km) > radius })
	return list[:n]
}

// ByText lists shops by name, town or postcode, for places that are not in
// the list of places.
func (x *Index) ByText(q string, product int64) (out []Entry) {
	key := fold(q)
	if len(key) < 2 {
		return nil
	}
	for _, e := range x.Shops {
		if e.Sells(product) && (strings.HasPrefix(fold(e.Town), key) || strings.HasPrefix(fold(e.Postcode), key) || strings.HasPrefix(fold(e.Postcode)+fold(e.Town), key) || strings.Contains(fold(e.Name), key)) {
			out = append(out, e)
		}
	}
	return out
}

// Town is a town with shops.
type Town struct {
	Name, Region, Country string
	Count                 int
}

// Towns lists the towns with live shops by region and name.
func (x *Index) Towns() (out []Town) {
	at := map[string]int{}
	for _, e := range x.Shops {
		key := e.Country + "|" + e.Region + "|" + fold(e.Town)
		i, ok := at[key]
		if !ok {
			i = len(out)
			at[key] = i
			out = append(out, Town{e.Town, e.Region, e.Country, 0})
		}
		out[i].Count++
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Country != b.Country {
			return a.Country < b.Country
		}
		if a.Region != b.Region {
			return a.Region < b.Region
		}
		return fold(a.Name) < fold(b.Name)
	})
	return out
}

// InTown lists the shops of a town.
func (x *Index) InTown(t Town, product int64) (out []Entry) {
	for _, e := range x.Shops {
		if fold(e.Town) == fold(t.Name) && e.Region == t.Region && e.Country == t.Country && e.Sells(product) {
			out = append(out, e)
		}
	}
	return out
}

// Shop returns a live shop.
func (x *Index) Shop(id int64) (Entry, bool) {
	for _, e := range x.Shops {
		if e.ID == id {
			return e, true
		}
	}
	for _, o := range x.Online {
		if o.ID == id {
			return Entry{Shop: o}, true
		}
	}
	return Entry{}, false
}

// Count records a search for the demand report.
func (s *Service) Count(x *Index, spot Spot, nearest []Hit) {
	if spot.ID == 0 {
		return
	}
	label := spot.Label
	if spot.Detail != "" {
		label += " (" + spot.Detail + ")"
	}
	s.count(label, len(x.Within(nearest, x.Settings.Radius)) == 0)
}

// MapLink opens the position on openstreetmap.org. It is a plain link: the
// pages load nothing from there.
func (e Entry) MapLink() string {
	n := func(v float64) string { return strconv.FormatFloat(v, 'f', 6, 64) }
	return "https://www.openstreetmap.org/?mlat=" + n(e.At.Lat) + "&mlon=" + n(e.At.Lon) + "#map=17/" + n(e.At.Lat) + "/" + n(e.At.Lon)
}
