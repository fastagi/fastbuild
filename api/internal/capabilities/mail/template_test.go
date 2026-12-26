package mail

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
)

var testBrand = Brand{Name: "Acme & Sons", SupportAddress: "help@acme.test", BaseURL: "https://app.acme.test/"}

func testCatalog(t *testing.T) *Catalog {
	t.Helper()
	catalog, err := NewCatalog(fstest.MapFS{
		"mail_reset.en.html.tmpl": {Data: []byte(`{{define "subject"}}Reset your {{.Brand.Name}} password{{end}}
{{define "content"}}<h2>Hello {{.Data.Name}}</h2>
<p>Your code is <code>{{.Data.Token}}</code>.</p>
<p><a href="{{.Brand.URL "/reset"}}">Reset password</a></p>{{end}}`)},
		"mail_reset.en.txt.tmpl": {Data: []byte(`{{define "content"}}Hello {{.Data.Name}},

Your code is {{.Data.Token}}.{{end}}`)},
		"mail_reset.zh-Hans.html.tmpl": {Data: []byte(`{{define "subject"}}重置 {{.Brand.Name}} 密码{{end}}
{{define "content"}}<h2>{{.Data.Name}}，你好</h2>
<p>验证码：<code>{{.Data.Token}}</code></p>{{end}}`)},
		"mail_reset.zh-Hans.txt.tmpl": {Data: []byte(`{{define "content"}}{{.Data.Name}}，你好

验证码：{{.Data.Token}}{{end}}`)},
		"mail_notice.en.html.tmpl": {Data: []byte(`{{define "subject"}}{{.Data.Title}}{{end}}
{{define "content"}}<p>{{.Data.Title}}</p><ul><li>One</li><li>Two</li></ul>
<p><a href="https://example.test/a?b=1&amp;c=2">Open</a></p>{{end}}`)},
		"other_ignored.en.html.tmpl": {Data: []byte(`not a template of this catalog {{`)},
		"README.md":                  {Data: []byte("ignored")},
	}, "mail_")
	if err != nil {
		t.Fatalf("NewCatalog() error = %v", err)
	}
	return catalog
}

type resetData struct{ Name, Token string }

func TestCatalogRendersEnglishWithSharedLayout(t *testing.T) {
	content, err := testCatalog(t).Render("reset", testBrand, resetData{Name: `<script>alert("x")</script>`, Token: "tok_1&2"})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if content.Locale != English {
		t.Fatalf("Locale = %q", content.Locale)
	}
	// The subject is a header: brand characters stay as written.
	if content.Subject != "Reset your Acme & Sons password" {
		t.Fatalf("Subject = %q", content.Subject)
	}
	for _, want := range []string{
		`<html lang="en">`,
		"<title>Reset your Acme &amp; Sons password</title>",
		"&lt;script&gt;",
		"tok_1&amp;2",
		`href="https://app.acme.test/reset"`,
		`href="https://app.acme.test/"`,
		"Sent by Acme &amp; Sons.",
		`href="mailto:help@acme.test"`,
	} {
		if !strings.Contains(content.HTML, want) {
			t.Errorf("HTML does not contain %q:\n%s", want, content.HTML)
		}
	}
	if strings.Contains(content.HTML, "<script>") {
		t.Fatalf("HTML contains an unescaped script:\n%s", content.HTML)
	}
	wantText := "Hello <script>alert(\"x\")</script>,\n\nYour code is tok_1&2.\n\n--\n" +
		"Sent by Acme & Sons. Need help? Contact help@acme.test.\nhttps://app.acme.test/\n"
	if content.Text != wantText {
		t.Fatalf("Text = %q, want %q", content.Text, wantText)
	}
}

func TestCatalogRendersSimplifiedChinese(t *testing.T) {
	content, err := testCatalog(t).Render("reset", testBrand, resetData{Name: "小明", Token: "tok_1"}, SimplifiedChinese)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if content.Locale != SimplifiedChinese || content.Subject != "重置 Acme & Sons 密码" {
		t.Fatalf("Locale = %q, Subject = %q", content.Locale, content.Subject)
	}
	for _, want := range []string{`<html lang="zh-Hans">`, "小明，你好", "验证码：<code>tok_1</code>", "此邮件由 Acme &amp; Sons 发送。", "如需帮助，请联系"} {
		if !strings.Contains(content.HTML, want) {
			t.Errorf("HTML does not contain %q:\n%s", want, content.HTML)
		}
	}
	wantText := "小明，你好\n\n验证码：tok_1\n\n--\n此邮件由 Acme & Sons 发送。如需帮助，请联系 help@acme.test。\nhttps://app.acme.test/\n"
	if content.Text != wantText {
		t.Fatalf("Text = %q, want %q", content.Text, wantText)
	}
}

func TestCatalogSelectsLocaleByPreferenceAndFallsBackToEnglish(t *testing.T) {
	catalog := testCatalog(t)
	tests := []struct {
		name        string
		template    string
		preferences []Locale
		want        Locale
	}{
		{name: "no preference", template: "reset", want: English},
		{name: "regional English", template: "reset", preferences: []Locale{"en-GB"}, want: English},
		{name: "mainland Chinese", template: "reset", preferences: []Locale{"zh-CN"}, want: SimplifiedChinese},
		{name: "bare Chinese", template: "reset", preferences: []Locale{"zh"}, want: SimplifiedChinese},
		{name: "scripted Chinese with region", template: "reset", preferences: []Locale{"zh-Hans-CN"}, want: SimplifiedChinese},
		{name: "traditional Chinese has no template", template: "reset", preferences: []Locale{"zh-TW"}, want: English},
		{name: "unsupported first, supported second", template: "reset", preferences: []Locale{"fr-FR", "zh-CN"}, want: SimplifiedChinese},
		{name: "unsupported only", template: "reset", preferences: []Locale{"fr", "de"}, want: English},
		{name: "template without the locale", template: "notice", preferences: []Locale{SimplifiedChinese}, want: English},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content, err := catalog.Render(tt.template, testBrand, map[string]string{"Name": "n", "Token": "t", "Title": "x"}, tt.preferences...)
			if err != nil {
				t.Fatalf("Render() error = %v", err)
			}
			if content.Locale != tt.want {
				t.Fatalf("Locale = %q, want %q", content.Locale, tt.want)
			}
		})
	}
}

func TestCatalogDerivesTextWhenNoTextTemplateExists(t *testing.T) {
	content, err := testCatalog(t).Render("notice", Brand{Name: "Acme"}, map[string]string{"Title": "Build <done>"})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if content.Subject != "Build <done>" {
		t.Fatalf("Subject = %q", content.Subject)
	}
	wantText := "Build <done>\n\n- One\n- Two\n\nOpen (https://example.test/a?b=1&c=2)\n\n--\nSent by Acme.\n"
	if content.Text != wantText {
		t.Fatalf("Text = %q, want %q", content.Text, wantText)
	}
	if strings.Contains(content.HTML, "mailto:") || strings.Contains(content.HTML, `<a href=""`) {
		t.Fatalf("layout links to an unconfigured brand:\n%s", content.HTML)
	}
}

func TestCatalogRejectsUnknownTemplateAndMissingData(t *testing.T) {
	catalog := testCatalog(t)
	if _, err := catalog.Render("missing", testBrand, nil); err == nil {
		t.Fatal("Render() of an unknown template succeeded")
	}
	if _, err := catalog.Render("reset", testBrand, map[string]string{"Name": "only"}); err == nil {
		t.Fatal("Render() with a missing value succeeded")
	}
	var nilCatalog *Catalog
	if _, err := nilCatalog.Render("reset", testBrand, nil); err == nil {
		t.Fatal("Render() on a nil catalog succeeded")
	}
}

func TestCatalogListsNamesAndLocales(t *testing.T) {
	catalog := testCatalog(t)
	if names := catalog.Names(); len(names) != 2 || names[0] != "notice" || names[1] != "reset" {
		t.Fatalf("Names() = %v", names)
	}
	if locales := catalog.Locales("reset"); len(locales) != 2 || locales[0] != English || locales[1] != SimplifiedChinese {
		t.Fatalf("Locales() = %v", locales)
	}
}

func TestNewCatalogRejectsBrokenTemplates(t *testing.T) {
	valid := `{{define "subject"}}S{{end}}{{define "content"}}<p>C</p>{{end}}`
	tests := map[string]fstest.MapFS{
		"no English version":        {"a.zh-Hans.html.tmpl": {Data: []byte(valid)}},
		"text without HTML":         {"a.en.html.tmpl": {Data: []byte(valid)}, "a.zh-Hans.txt.tmpl": {Data: []byte(`{{define "content"}}x{{end}}`)}},
		"missing subject":           {"a.en.html.tmpl": {Data: []byte(`{{define "content"}}x{{end}}`)}},
		"missing content":           {"a.en.html.tmpl": {Data: []byte(`{{define "subject"}}x{{end}}`)}},
		"text missing content":      {"a.en.html.tmpl": {Data: []byte(valid)}, "a.en.txt.tmpl": {Data: []byte(`plain`)}},
		"content outside a block":   {"a.en.html.tmpl": {Data: []byte(valid + "<p>stray</p>")}},
		"syntax error":              {"a.en.html.tmpl": {Data: []byte(`{{define "subject"}}`)}},
		"no locale in the name":     {"a.html.tmpl": {Data: []byte(valid)}},
		"non-canonical locale":      {"a.zh-hans.html.tmpl": {Data: []byte(valid)}},
		"unknown template kind":     {"a.en.md.tmpl": {Data: []byte(valid)}},
		"malformed locale":          {"a.e!.html.tmpl": {Data: []byte(valid)}},
		"text syntax error":         {"a.en.html.tmpl": {Data: []byte(valid)}, "a.en.txt.tmpl": {Data: []byte(`{{define "content"}}{{end`)}},
		"missing english for extra": {"a.en.html.tmpl": {Data: []byte(valid)}, "b.fr.html.tmpl": {Data: []byte(valid)}},
	}
	for name, files := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := NewCatalog(files, ""); err == nil {
				t.Fatal("NewCatalog() succeeded")
			}
		})
	}
}

func TestMustCatalogPanicsOnBrokenTemplates(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("MustCatalog() did not panic")
		}
	}()
	MustCatalog(fstest.MapFS{"a.en.html.tmpl": {Data: []byte(`{{`)}}, "")
}

func TestBrandURL(t *testing.T) {
	tests := []struct{ base, path, want string }{
		{"https://app.test/", "/reset", "https://app.test/reset"},
		{"https://app.test/base", "reset", "https://app.test/base/reset"},
		{"https://app.test", "", "https://app.test"},
		{"", "/reset", ""},
	}
	for _, tt := range tests {
		if got := (Brand{BaseURL: tt.base}).URL(tt.path); got != tt.want {
			t.Errorf("Brand{%q}.URL(%q) = %q, want %q", tt.base, tt.path, got, tt.want)
		}
	}
}

func TestParseLocale(t *testing.T) {
	valid := map[string]Locale{
		"en": "en", "EN-us": "en-US", "zh_hans": "zh-Hans", "ZH-HANS-cn": "zh-Hans-CN", " pt-BR ": "pt-BR", "es-419": "es-419",
	}
	for input, want := range valid {
		if got, ok := ParseLocale(input); !ok || got != want {
			t.Errorf("ParseLocale(%q) = %q, %t; want %q", input, got, ok, want)
		}
	}
	for _, input := range []string{"", "*", "e", "english", "en-", "en--US", "en-US!", "12-AB", strings.Repeat("a-", 20) + "a"} {
		if got, ok := ParseLocale(input); ok {
			t.Errorf("ParseLocale(%q) = %q, want rejection", input, got)
		}
	}
}

func TestParseAcceptLanguage(t *testing.T) {
	tests := []struct {
		header string
		want   []Locale
	}{
		{"zh-CN,zh;q=0.9,en;q=0.8", []Locale{"zh-CN", "zh", "en"}},
		{"en;q=0.5, zh-Hans;q=0.9, *;q=0.1", []Locale{"zh-Hans", "en"}},
		{"fr;q=0, de;q=abc, en-gb", []Locale{"en-GB"}},
		{"", nil},
		{"\r\nX-Injected: 1", nil},
	}
	for _, tt := range tests {
		got := ParseAcceptLanguage(tt.header)
		if len(got) != len(tt.want) {
			t.Errorf("ParseAcceptLanguage(%q) = %v, want %v", tt.header, got, tt.want)
			continue
		}
		for index := range got {
			if got[index] != tt.want[index] {
				t.Errorf("ParseAcceptLanguage(%q) = %v, want %v", tt.header, got, tt.want)
			}
		}
	}
	if got := ParseAcceptLanguage(strings.Repeat("en,", 500)); len(got) > maxAcceptLanguageTags {
		t.Fatalf("ParseAcceptLanguage kept %d tags", len(got))
	}
}

func TestLocaleContext(t *testing.T) {
	if got := LocalesFromContext(context.Background()); got != nil {
		t.Fatalf("LocalesFromContext() = %v", got)
	}
	base := context.Background()
	if ContextWithLocales(base) != base {
		t.Fatal("ContextWithLocales() without locales must return the context unchanged")
	}
	ctx := ContextWithLocales(base, SimplifiedChinese, English)
	if got := LocalesFromContext(ctx); len(got) != 2 || got[0] != SimplifiedChinese || got[1] != English {
		t.Fatalf("LocalesFromContext() = %v", got)
	}
}

func TestHTMLToText(t *testing.T) {
	tests := map[string]struct{ html, want string }{
		"paragraphs and breaks": {"<h2>Title</h2>\n<p>First   line<br>second &amp; third</p><p>Next</p>", "Title\n\nFirst line\nsecond & third\n\nNext"},
		"links":                 {`<p>See <a href="https://a.test/x">the page</a> or <a href="mailto:h@a.test">h@a.test</a> or <a href="javascript:x()">bad</a>.</p>`, "See the page (https://a.test/x) or h@a.test or bad."},
		"same link text":        {`<a href='https://a.test'>https://a.test</a>`, "https://a.test"},
		"dropped content":       {"<style>p{}</style><script>alert(1)</script><!-- note --><p>Kept</p>", "Kept"},
		"lists":                 {"<ul><li>One</li><li>Two</li></ul>", "- One\n- Two"},
		"unterminated tag":      {"Text <b", "Text"},
		"empty":                 {"", ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := HTMLToText(tt.html); got != tt.want {
				t.Fatalf("HTMLToText() = %q, want %q", got, tt.want)
			}
		})
	}
}
