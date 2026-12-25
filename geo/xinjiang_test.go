package geo

import "testing"

func TestXinjiangNationalTime(t *testing.T) {
	r, err := LoadEmbeddedResolver()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range [][2]float64{{41.172681, 80.259687}, {39.714762, 76.168288}, {43.8189, 87.5854}} {
		got, err := r.Resolve(p[0], p[1])
		if err != nil || got.Country != "CN" || got.Timezone != "Asia/Shanghai" {
			t.Fatalf("%v: %+v %v", p, got, err)
		}
	}
}

func TestZhuhaiCoastAndMacau(t *testing.T) {
	r, err := LoadEmbeddedResolver()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		lat, lon      float64
		country, zone string
	}{
		{22.177904, 113.518236, "CN", "Asia/Shanghai"},
		{22.193, 113.541, "MO", "Asia/Macau"},
	} {
		got, err := r.Resolve(tc.lat, tc.lon)
		if err != nil || got.Country != tc.country || got.Timezone != tc.zone {
			t.Errorf("%v: %+v %v", tc, got, err)
		}
	}
}
