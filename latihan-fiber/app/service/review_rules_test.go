package service

import (
	"slices"
	"testing"
)

func TestNormalizeTags(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{name: "Huruf besar dan spasi di tepi", in: []string{" tugas-Banyak ", "SANTAI"}, want: []string{"tugas-banyak", "santai"}},
		{name: "Duplikat setelah normalisasi", in: []string{"Seru", "seru", "SERU"}, want: []string{"seru"}},
		{name: "String kosong dibuang", in: []string{"", " ", "praktis"}, want: []string{"praktis"}},
		{name: "Urutan kemunculan pertama dipertahankan", in: []string{"b", "a", "B"}, want: []string{"b", "a"}},
		{name: "Input kosong", in: []string{}, want: []string{}},
		{name: "Input nil", in: nil, want: []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NormalizeTags(tt.in)

			if !slices.Equal(got, tt.want) {
				t.Errorf("NormalizeTags(%q) = %q, seharusnya %q", tt.in, got, tt.want)
			}
			if got == nil {
				t.Errorf("NormalizeTags(%q) mengembalikan nil", tt.in)
			}
		})
	}
}
