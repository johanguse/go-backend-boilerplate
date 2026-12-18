package fiscal

import "strings"

// BrazilianState describes a Brazilian UF code and name.
type BrazilianState struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// BrazilianStates lists all 27 Brazilian federative units.
var BrazilianStates = []BrazilianState{
	{"AC", "Acre"},
	{"AL", "Alagoas"},
	{"AP", "Amapá"},
	{"AM", "Amazonas"},
	{"BA", "Bahia"},
	{"CE", "Ceará"},
	{"DF", "Distrito Federal"},
	{"ES", "Espírito Santo"},
	{"GO", "Goiás"},
	{"MA", "Maranhão"},
	{"MT", "Mato Grosso"},
	{"MS", "Mato Grosso do Sul"},
	{"MG", "Minas Gerais"},
	{"PA", "Pará"},
	{"PB", "Paraíba"},
	{"PR", "Paraná"},
	{"PE", "Pernambuco"},
	{"PI", "Piauí"},
	{"RJ", "Rio de Janeiro"},
	{"RN", "Rio Grande do Norte"},
	{"RS", "Rio Grande do Sul"},
	{"RO", "Rondônia"},
	{"RR", "Roraima"},
	{"SC", "Santa Catarina"},
	{"SP", "São Paulo"},
	{"SE", "Sergipe"},
	{"TO", "Tocantins"},
}

// CleanDigits strips all non-numeric characters from s.
func CleanDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ValidateCPFCNPJ validates a Brazilian CPF (11 digits) or CNPJ (14 digits) using mod-11 check digits.
func ValidateCPFCNPJ(raw string) (docType string, valid bool) {
	d := CleanDigits(raw)
	switch len(d) {
	case 11:
		return "cpf", validateCPF(d)
	case 14:
		return "cnpj", validateCNPJ(d)
	default:
		return "unknown", false
	}
}

func allSameDigit(s string) bool {
	for i := 1; i < len(s); i++ {
		if s[i] != s[0] {
			return false
		}
	}
	return true
}

func validateCPF(d string) bool {
	if len(d) != 11 || allSameDigit(d) {
		return false
	}
	sum := 0
	for i := range 9 {
		sum += int(d[i]-'0') * (10 - i)
	}
	rem := (sum * 10) % 11
	if rem == 10 {
		rem = 0
	}
	if rem != int(d[9]-'0') {
		return false
	}

	sum = 0
	for i := range 10 {
		sum += int(d[i]-'0') * (11 - i)
	}
	rem = (sum * 10) % 11
	if rem == 10 {
		rem = 0
	}
	return rem == int(d[10]-'0')
}

func validateCNPJ(d string) bool {
	if len(d) != 14 || allSameDigit(d) {
		return false
	}
	w1 := []int{5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}
	sum := 0
	for i, w := range w1 {
		sum += int(d[i]-'0') * w
	}
	rem := sum % 11
	check1 := 0
	if rem >= 2 {
		check1 = 11 - rem
	}
	if check1 != int(d[12]-'0') {
		return false
	}

	w2 := []int{6, 5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}
	sum = 0
	for i, w := range w2 {
		sum += int(d[i]-'0') * w
	}
	rem = sum % 11
	check2 := 0
	if rem >= 2 {
		check2 = 11 - rem
	}
	return check2 == int(d[13]-'0')
}
