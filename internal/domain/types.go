// Package domain finds the nearest shops that sell a brand.
package domain

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"zenvosoft.com/stockist-finder-website/internal/platform/store"
)

// States of a shop. Only live shops are public.
const (
	Draft  = "draft"
	Live   = "live"
	Closed = "closed"
)

// States lists them in the order of the pages.
var States = []string{Draft, Live, Closed}

// Kinds of messages that visitors send.
var Kinds = []string{"A shop is missing here", "This shop has closed", "The address or hours are wrong", "The shop does not sell it", "Something else"}

// Day is a calendar date such as 2026-03-01. Days compare as text.
type Day string

// DayOf is the local date of a moment. The zero time gives an empty day.
func DayOf(t time.Time) Day {
	if t.IsZero() {
		return ""
	}
	return Day(t.Local().Format(time.DateOnly))
}

// Today is the date on the server.
func Today() Day { return DayOf(time.Now()) }

// Text is the readable date.
func (d Day) Text() string {
	t, err := time.Parse(time.DateOnly, string(d))
	if err != nil {
		return "–"
	}
	return t.Format("2 Jan 2006")
}

// Settings of the website.
type Settings struct {
	store.Meta
	Address    string  `json:"address"` // public address, such as https://shops.example.com
	Intro      string  `json:"intro"`
	Source     string  `json:"source"` // where the coordinates come from, shown in the footer
	Privacy    string  `json:"privacy"`
	Miles      bool    `json:"miles"`
	Radius     float64 `json:"radius"` // in the unit of the site
	Suggest    bool    `json:"suggest"`
	KeepDays   int64   `json:"keep_days"`   // messages are erased after this time
	VerifyDays int64   `json:"verify_days"` // a shop must be confirmed again after this time
}

// Unit is km or mi.
func (s Settings) Unit() string {
	if s.Miles {
		return "mi"
	}
	return "km"
}

// Of turns kilometres into the unit of the site.
func (s Settings) Of(km float64) float64 {
	if s.Miles {
		return km / 1.609344
	}
	return km
}

// Show prints a distance. A shop that is only known by its postcode gets a
// round number.
func (s Settings) Show(km float64, approx bool) string {
	if approx {
		return fmt.Sprintf("about %.0f %s", math.Max(1, s.Of(km)), s.Unit())
	}
	return fmt.Sprintf("%.1f %s", s.Of(km), s.Unit())
}

// Product is something that shops sell.
type Product struct {
	store.Meta
	Code   string `json:"code"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

// Place is a town or a postcode with its position, for the search.
type Place struct {
	store.Meta
	Country  string `json:"country"` // two letters or empty
	Postcode string `json:"postcode"`
	Name     string `json:"name"`
	Region   string `json:"region"`
	Point
}

// Label is the readable name of the place.
func (p Place) Label() string { return strings.TrimSpace(p.Postcode + " " + p.Name) }

// Point is a position in decimal degrees (WGS 84).
type Point struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

const earthRadius = 6371.0088 // mean radius in km

// Distance is the length of the shortest way over the surface of the earth in
// km, by the haversine formula:
//
//	h = sin²(Δlat÷2) + cos(lat1) × cos(lat2) × sin²(Δlon÷2)
//	distance = 2 × radius × asin(√h)
func Distance(a, b Point) float64 {
	const rad = math.Pi / 180
	dLat, dLon := (b.Lat-a.Lat)*rad/2, (b.Lon-a.Lon)*rad/2
	h := math.Sin(dLat)*math.Sin(dLat) + math.Cos(a.Lat*rad)*math.Cos(b.Lat*rad)*math.Sin(dLon)*math.Sin(dLon)
	return 2 * earthRadius * math.Asin(math.Sqrt(math.Min(1, h)))
}

// Shop is a seller.
type Shop struct {
	store.Meta
	Code     string  `json:"code"`
	Name     string  `json:"name"`
	Online   bool    `json:"online"` // sells only on the internet
	Street   string  `json:"street"`
	Postcode string  `json:"postcode"`
	Town     string  `json:"town"`
	Region   string  `json:"region"`
	Country  string  `json:"country"`
	Phone    string  `json:"phone"`
	Web      string  `json:"web"`
	Hours    string  `json:"hours"` // one line for each rule
	Note     string  `json:"note"`  // public
	HasPoint bool    `json:"has_point"`
	Point            // entered or imported
	Products []int64 `json:"products"`
	Status   string  `json:"status"`
	Verified Day     `json:"verified"` // last time somebody confirmed the entry
}

// Address is one line.
func (s Shop) Address() string {
	parts := []string{}
	for _, x := range []string{s.Street, strings.TrimSpace(s.Postcode + " " + s.Town), s.Country} {
		if x != "" {
			parts = append(parts, x)
		}
	}
	return strings.Join(parts, ", ")
}

// Sells reports whether the shop has a product. Zero means any product.
func (s Shop) Sells(product int64) bool {
	for _, id := range s.Products {
		if id == product {
			return true
		}
	}
	return product == 0
}

var hourLine = regexp.MustCompile(`^(Mo|Tu|We|Th|Fr|Sa|Su)([-,](Mo|Tu|We|Th|Fr|Sa|Su))* ([01]\d|2[0-3]):[0-5]\d-([01]\d|2[0-4]):[0-5]\d$`)

// HourLines splits the opening hours into lines.
func (s Shop) HourLines() []string {
	if s.Hours == "" {
		return nil
	}
	return strings.Split(s.Hours, "\n")
}

// SearchHours returns only the lines that search engines can read, such as
// "Mo-Fr 09:00-18:00".
func (s Shop) SearchHours() (out []string) {
	for _, x := range s.HourLines() {
		if hourLine.MatchString(x) {
			out = append(out, x)
		}
	}
	return out
}

// Message is a hint from a visitor.
type Message struct {
	store.Meta
	Kind   string `json:"kind"`
	ShopID int64  `json:"shop_id"`
	Text   string `json:"text"`
	Email  string `json:"email"` // personal data, optional
	Done   bool   `json:"done"`
	By     string `json:"by"`
	Answer string `json:"answer"` // what was done about it
}

// Demand counts the searches for a place in a month. It holds no data about
// the visitor.
type Demand struct {
	store.Meta
	Month string `json:"month"`
	Place string `json:"place"`
	Count int64  `json:"count"`
	Far   int64  `json:"far"` // searches without a shop within the radius
}

var letters = strings.NewReplacer("ä", "a", "á", "a", "à", "a", "â", "a", "ã", "a", "å", "a", "ą", "a", "æ", "a", "ç", "c", "č", "c", "ć", "c", "ď", "d", "é", "e", "è", "e", "ê", "e", "ë", "e", "ě", "e", "ę", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i", "ł", "l", "ñ", "n", "ń", "n", "ň", "n", "ö", "o", "ó", "o", "ò", "o", "ô", "o", "õ", "o", "ő", "o", "ø", "o", "œ", "o", "ř", "r", "š", "s", "ś", "s", "ş", "s", "ß", "ss",
	"ť", "t", "ü", "u", "ú", "u", "ù", "u", "û", "u", "ů", "u", "ű", "u", "ý", "y", "ž", "z", "ź", "z", "ż", "z")
var doubles = strings.NewReplacer("ae", "a", "oe", "o", "ue", "u")

// fold makes names comparable: Köln, KOELN and Koln become the same, and signs
// and spaces do not count.
func fold(v string) string {
	v = letters.Replace(strings.ToLower(v))
	return doubles.Replace(strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r > 0x24f {
			return r
		}
		return -1
	}, v))
}
