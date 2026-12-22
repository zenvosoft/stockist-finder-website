package domain

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func near(t *testing.T, what string, got, want, by float64) {
	t.Helper()
	if math.Abs(got-want) > by {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func TestDistance(t *testing.T) {
	// One degree is 6371.0088 × π ÷ 180 = 111.195 km. A quarter of a circle
	// is 90 of them, half a circle 180.
	near(t, "one degree north", Distance(Point{10, 5}, Point{11, 5}), 111.195, 0.001)
	near(t, "one degree east on the equator", Distance(Point{0, 5}, Point{0, 6}), 111.195, 0.001)
	near(t, "to the pole", Distance(Point{0, 0}, Point{90, 0}), 10007.557, 0.001)
	near(t, "to the other side", Distance(Point{0, 0}, Point{0, 180}), 20015.115, 0.001)
	near(t, "over the date line", Distance(Point{0, 179.5}, Point{0, -179.5}), 111.195, 0.001)
	near(t, "same point", Distance(Point{52.5, 13.4}, Point{52.5, 13.4}), 0, 1e-9)
	// On 60 degrees north a circle is half as long as the equator. The
	// shortest way over one degree is very close to 111.195 ÷ 2.
	near(t, "one degree east on 60 north", Distance(Point{60, 0}, Point{60, 1}), 55.597, 0.002)
	near(t, "miles", Settings{Miles: true}.Of(16.09344), 10, 1e-9)
}

func TestCentre(t *testing.T) {
	c := centre([]Point{{0, 179}, {0, -179}})
	near(t, "latitude", c.Lat, 0, 1e-9)
	near(t, "longitude", math.Abs(c.Lon), 180, 1e-9)
}

func TestFold(t *testing.T) {
	for _, x := range []string{"Köln", "KOELN", "koln", " Koeln "} {
		if fold(x) != "koln" {
			t.Errorf("%q became %q", x, fold(x))
		}
	}
	if fold("St. Pölten-Süd") != "stpoltensud" || fold("SW1A 1AA") != "sw1a1aa" {
		t.Error("signs and spaces must not count")
	}
}

func site(places ...Place) *Index {
	x := &Index{byID: map[int64]int{}, Settings: Settings{Radius: 25}}
	for i, p := range places {
		p.ID = int64(i + 1)
		x.byID[p.ID] = i
		x.places = append(x.places, indexed{p, fold(p.Postcode), fold(p.Name)})
	}
	return x
}

func labels(list []Spot) string {
	out := []string{}
	for _, x := range list {
		out = append(out, x.Label+"/"+x.Detail)
	}
	return strings.Join(out, "; ")
}

func TestFind(t *testing.T) {
	x := site(
		Place{Country: "DE", Postcode: "10115", Name: "Berlin", Region: "Berlin", Point: Point{52.0, 13.0}},
		Place{Country: "DE", Postcode: "10117", Name: "Berlin", Region: "Berlin", Point: Point{54.0, 13.0}},
		Place{Country: "DE", Postcode: "16321", Name: "Bernau", Region: "Brandenburg", Point: Point{52.7, 13.6}},
		Place{Country: "AT", Postcode: "1010", Name: "Wien", Region: "Wien", Point: Point{48.2, 16.4}},
		Place{Country: "CH", Postcode: "1010", Name: "Lausanne", Region: "Vaud", Point: Point{46.5, 6.7}},
	)
	for q, want := range map[string]string{
		"10115":        "10115 Berlin/Berlin, DE",
		"10115 berlin": "10115 Berlin/Berlin, DE",
		"BERLIN":       "Berlin/Berlin, DE",
		"ber":          "Berlin/Berlin, DE; Bernau/Brandenburg, DE",
		"1010":         "1010 Wien/Wien, AT; 1010 Lausanne/Vaud, CH",
		"be":           "",
		"?":            "",
		"Paris":        "",
	} {
		if got := labels(x.Find(q)); got != want {
			t.Errorf("%q: got %q, want %q", q, got, want)
		}
	}
	near(t, "middle of the town", x.Find("Berlin")[0].Lat, 53, 1e-6)
	if s, ok := x.Spot(1, true); !ok || math.Abs(s.Lat-53) > 1e-6 {
		t.Error("a link to a town must give the same middle")
	}
}

func TestNearestAndApprox(t *testing.T) {
	x := site(Place{Country: "DE", Postcode: "10115", Name: "Berlin", Point: Point{50, 10}})
	x.locate([]Shop{
		{Name: "Far", Town: "A", HasPoint: true, Point: Point{51, 10}, Products: []int64{1}},
		{Name: "Code", Town: "B", Postcode: "10115", Country: "DE"},
		{Name: "Close", Town: "C", HasPoint: true, Point: Point{50.1, 10}, Products: []int64{1}},
		{Name: "Unknown", Town: "D"},
		{Name: "Web", Online: true},
	})
	list := x.Nearest(Point{50, 10}, 0)
	if len(list) != 3 || list[0].Name != "Code" || !list[0].Approx || list[1].Name != "Close" || list[2].Name != "Far" {
		t.Fatalf("wrong order: %+v", list)
	}
	near(t, "0.1 degree", list[1].Km, 11.1195, 0.001)
	if got := x.Within(list, 25); len(got) != 2 {
		t.Errorf("%d shops within 25 km, want 2", len(got))
	}
	if got := x.Nearest(Point{50, 10}, 1); len(got) != 2 {
		t.Errorf("%d shops with the product, want 2", len(got))
	}
	if len(x.Online) != 1 {
		t.Error("the online shop is missing")
	}
}

func TestPosition(t *testing.T) {
	s, err := Position("52.51999, 13.40495")
	if err != nil || s.Lat != 52.52 || s.Lon != 13.4 {
		t.Errorf("got %+v, %v", s, err)
	}
	for _, bad := range []string{"", "x", "91,0", "52", "0,0", "NaN,1"} {
		if _, err := Position(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
}

func TestHours(t *testing.T) {
	s := Shop{Hours: "Mo-Fr 09:00-18:00\nSa 09:00-13:00\nClosed on holidays\nMo-Fr 9-18"}
	if got := s.SearchHours(); len(got) != 2 {
		t.Errorf("got %q", got)
	}
}

func TestGeoNamesFile(t *testing.T) {
	raw := "DE\t10115\tBerlin\tBerlin\tBE\t\t00\tBerlin, Stadt\t11000\t52.5323\t13.3846\t6\nDE\t10117\tBerlin\tBerlin\tBE\t\t00\tBerlin, Stadt\t11000\t52.517\t13.3872\t6\n"
	list, err := table([]byte(raw), PlaceColumns[:3], PlaceColumns[3:])
	if err != nil || len(list) != 2 || list[0]["postcode"] != "10115" || list[1]["lat"] != "52.517" {
		t.Errorf("got %v, %v", list, err)
	}
}

func BenchmarkSearch(b *testing.B) {
	var places []Place
	for i := 0; i < 40000; i++ {
		places = append(places, Place{Country: "DE", Postcode: fmt.Sprint(10000 + i), Name: fmt.Sprint("Town ", i), Point: Point{47 + float64(i%800)/100, 6 + float64(i%900)/100}})
	}
	x := site(places...)
	var shops []Shop
	for i := 0; i < 5000; i++ {
		shops = append(shops, Shop{Name: fmt.Sprint("Shop ", i), HasPoint: true, Point: places[i*7].Point})
	}
	x.locate(shops)
	b.ResetTimer()
	start := time.Now()
	for i := 0; i < b.N; i++ {
		x.Nearest(x.Find("23456")[0].Point, 0)
	}
	b.ReportMetric(float64(time.Since(start).Microseconds())/float64(b.N)/1000, "ms/search")
}
