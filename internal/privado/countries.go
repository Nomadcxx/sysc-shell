package privado

// countryCodes maps the names in Privado's list to ISO 3166 codes. The list
// uses its own spelling for several of them.
var countryCodes = map[string]string{
	"Albania": "AL", "Argentina": "AR", "Australia": "AU", "Austria": "AT", "Belgium": "BE",
	"Brazil": "BR", "Bulgaria": "BG", "Canada": "CA", "Czech Republic": "CZ", "Denmark": "DK",
	"Finland": "FI", "France": "FR", "Germany": "DE", "Greece": "GR", "Hong Kong, SAR China": "HK",
	"Hungary": "HU", "Iceland": "IS", "India": "IN", "Indonesia": "ID", "Ireland": "IE",
	"Israel": "IL", "Italy": "IT", "Japan": "JP", "Korea (South)": "KR", "Latvia": "LV",
	"Malaysia": "MY", "Mexico": "MX", "Netherlands": "NL", "New Zealand": "NZ", "Norway": "NO",
	"Philippines": "PH", "Poland": "PL", "Portugal": "PT", "Romania": "RO", "Russian Federation": "RU",
	"Serbia": "RS", "Singapore": "SG", "Slovakia": "SK", "Slovenia": "SI", "South Africa": "ZA",
	"Spain": "ES", "Sweden": "SE", "Switzerland": "CH", "Taiwan, Republic of China": "TW", "Thailand": "TH",
	"Turkey": "TR", "USA": "US", "Ukraine": "UA", "United Kingdom": "GB",
}

// CountryCode is the two-letter code of a country as Privado spells it, or "".
func CountryCode(name string) string { return countryCodes[name] }
