package mail

import (
	"context"
	"sort"
	"strconv"
	"strings"
)

// Locale is a BCP 47 language tag in canonical casing, such as "en" or "zh-Hans".
type Locale string

const (
	// English is the locale every template must provide and the final fallback.
	English Locale = "en"
	// SimplifiedChinese is the second locale the built-in messages ship with.
	SimplifiedChinese Locale = "zh-Hans"
)

const (
	maxLocaleLength         = 35
	maxAcceptLanguageLength = 512
	maxAcceptLanguageTags   = 10
)

// ParseLocale canonicalizes one language tag. It reports false for a tag that is not well formed.
func ParseLocale(tag string) (Locale, bool) {
	tag = strings.ReplaceAll(strings.TrimSpace(tag), "_", "-")
	if tag == "" || len(tag) > maxLocaleLength {
		return "", false
	}
	parts := strings.Split(tag, "-")
	for index, part := range parts {
		if part == "" || len(part) > 8 || !isAlphanumeric(part) {
			return "", false
		}
		switch {
		case index == 0:
			if len(part) < 2 || len(part) > 3 || !isAlpha(part) {
				return "", false
			}
			parts[index] = strings.ToLower(part)
		case len(part) == 4 && isAlpha(part):
			parts[index] = strings.ToUpper(part[:1]) + strings.ToLower(part[1:])
		case len(part) == 2 && isAlpha(part):
			parts[index] = strings.ToUpper(part)
		default:
			parts[index] = strings.ToLower(part)
		}
	}
	return Locale(strings.Join(parts, "-")), true
}

// ParseAcceptLanguage returns the well-formed tags of an Accept-Language header, most preferred
// first. Wildcards, malformed tags, and tags with a zero quality are dropped.
func ParseAcceptLanguage(header string) []Locale {
	if len(header) > maxAcceptLanguageLength {
		header = header[:maxAcceptLanguageLength]
	}
	type weighted struct {
		locale  Locale
		quality float64
	}
	var entries []weighted
	for _, item := range strings.Split(header, ",") {
		if len(entries) == maxAcceptLanguageTags {
			break
		}
		tag, parameters, _ := strings.Cut(item, ";")
		locale, ok := ParseLocale(tag)
		if !ok {
			continue
		}
		quality := 1.0
		if value, found := strings.CutPrefix(strings.TrimSpace(parameters), "q="); found {
			parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil || parsed <= 0 || parsed > 1 {
				continue
			}
			quality = parsed
		}
		entries = append(entries, weighted{locale: locale, quality: quality})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].quality > entries[j].quality })
	locales := make([]Locale, 0, len(entries))
	for _, entry := range entries {
		locales = append(locales, entry.locale)
	}
	return locales
}

// candidates lists the locales that can stand in for l, most specific first: the tag itself, the
// Simplified Chinese form of a mainland-style Chinese tag, then each shorter prefix. English is
// not included; a catalog falls back to it after every preference is exhausted.
func (l Locale) candidates() []Locale {
	if l == "" {
		return nil
	}
	parts := strings.Split(string(l), "-")
	candidates := []Locale{l}
	if parts[0] == "zh" && l != SimplifiedChinese && simplifiedChinese(parts[1:]) {
		candidates = append(candidates, SimplifiedChinese)
	}
	for length := len(parts) - 1; length >= 1; length-- {
		candidates = append(candidates, Locale(strings.Join(parts[:length], "-")))
	}
	return candidates
}

// simplifiedChinese reports whether the subtags after "zh" name Simplified Chinese: the Hans
// script, or no script with no region or a region that writes Simplified Chinese.
func simplifiedChinese(subtags []string) bool {
	if len(subtags) == 0 {
		return true
	}
	switch subtags[0] {
	case "Hans", "CN", "SG", "MY":
		return true
	}
	return false
}

type localeContextKey struct{}

// ContextWithLocales records the reader's language preferences, most preferred first, for mail
// rendered later with this context.
func ContextWithLocales(ctx context.Context, locales ...Locale) context.Context {
	if len(locales) == 0 {
		return ctx
	}
	return context.WithValue(ctx, localeContextKey{}, append([]Locale(nil), locales...))
}

// LocalesFromContext returns the preferences recorded by ContextWithLocales, or nil.
func LocalesFromContext(ctx context.Context) []Locale {
	if ctx == nil {
		return nil
	}
	if locales, ok := ctx.Value(localeContextKey{}).([]Locale); ok {
		return locales
	}
	return nil
}

func isAlpha(value string) bool {
	for _, char := range value {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') {
			return false
		}
	}
	return true
}

func isAlphanumeric(value string) bool {
	for _, char := range value {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') {
			return false
		}
	}
	return true
}
