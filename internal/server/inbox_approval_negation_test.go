package server

import "testing"

func TestIsApprovalAffirmation_RespectsNegationsForOkeGas(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"Oke gas", true},
		{"ok gas kerjakan", true},
		{"Oke gas, tolong buat kartu approval dulu (jangan langsung eksekusi sebelum saya klik Setujui)", false},
		{"ok gas tapi tunggu dulu", false},
		{"Oke gas namun jangan deploy", false},
		{"Setuju, gas sesuai rekomendasi", true},
		{"Setuju tapi jangan eksekusi dulu", false},
		{"Gas lanjutkan", true},
		{"Gas tapi jangan hapus data", false},
	}
	for _, tc := range cases {
		if got := isApprovalAffirmation(tc.text); got != tc.want {
			t.Errorf("isApprovalAffirmation(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}
