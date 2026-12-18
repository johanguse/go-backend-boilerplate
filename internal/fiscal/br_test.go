package fiscal

import "testing"

func TestValidateCPFCNPJ(t *testing.T) {
	cases := []struct {
		input    string
		wantType string
		wantOK   bool
	}{
		{"52998224725", "cpf", true},
		{"529.982.247-25", "cpf", true},
		{"111.111.111-11", "cpf", false},
		{"52998224720", "cpf", false},
		{"11.222.333/0001-81", "cnpj", true},
		{"11222333000182", "cnpj", false},
		{"00.000.000/0000-00", "cnpj", false},
		{"12345", "unknown", false},
	}
	for _, tc := range cases {
		gotType, gotOK := ValidateCPFCNPJ(tc.input)
		if gotType != tc.wantType || gotOK != tc.wantOK {
			t.Errorf("ValidateCPFCNPJ(%q) = (%q, %v), want (%q, %v)", tc.input, gotType, gotOK, tc.wantType, tc.wantOK)
		}
	}
	if len(BrazilianStates) != 27 {
		t.Fatalf("expected 27 Brazilian states, got %d", len(BrazilianStates))
	}
}
