package mail

import (
	"bytes"
	"embed"
	"fmt"
	htmltemplate "html/template"
	"io/fs"
	"net/url"
	"sort"
	"strings"
	texttemplate "text/template"
	"text/template/parse"
)

//go:embed templates/layout.html.tmpl templates/layout.txt.tmpl
var layoutFiles embed.FS

const (
	templateSuffix     = ".tmpl"
	htmlTemplateSuffix = ".html" + templateSuffix
	textTemplateSuffix = ".txt" + templateSuffix
	subjectBlock       = "subject"
	contentBlock       = "content"
)

// Brand is the product identity every message shows. It comes from configuration, so a template
// never spells the product name.
type Brand struct {
	Name           string
	SupportAddress string
	BaseURL        string
}

// URL joins a path onto the brand's base URL, for links such as {{.Brand.URL "/reset-password"}}.
// It returns an empty string when no base URL is configured.
func (b Brand) URL(path string) string {
	base := strings.TrimRight(strings.TrimSpace(b.BaseURL), "/")
	if base == "" {
		return ""
	}
	if path == "" {
		return base
	}
	return base + "/" + strings.TrimLeft(path, "/")
}

// Content is one rendered message body, ready to be addressed.
type Content struct {
	Subject string
	HTML    string
	Text    string
	// Locale is the locale of the template that was used.
	Locale Locale
}

// templateData is what every template and the layout execute with.
type templateData struct {
	Brand   Brand
	Locale  Locale
	Subject string
	// Data is the caller's value for this message.
	Data any
	// Content is the rendered text body; only the text layout reads it.
	Content string
}

type localizedTemplate struct {
	html    *htmltemplate.Template
	subject *texttemplate.Template
	// text is nil when the message has no paired text template; the text part is then derived
	// from the rendered HTML.
	text *texttemplate.Template
}

// Catalog is a parsed set of message templates that share the capability's layout.
//
// A catalog reads template files from the root of a file system, one message per name:
//
//	<prefix><name>.<locale>.html.tmpl   required; defines "subject" and "content"
//	<prefix><name>.<locale>.txt.tmpl    optional; defines "content" for the text part
//
// Every name needs an English ("en") HTML template. Without a text template the text part is
// derived from the HTML. The HTML is rendered with html/template, so values are escaped for
// their context; the subject and the text part are rendered with text/template.
type Catalog struct {
	templates  map[string]map[Locale]*localizedTemplate
	layoutText *texttemplate.Template
}

// NewCatalog parses every template file at the root of fsys whose name starts with prefix. A
// file that looks like a template but is misnamed, incomplete, or does not parse is an error, so
// a broken template stops start-up instead of the first send.
func NewCatalog(fsys fs.FS, prefix string) (*Catalog, error) {
	layoutHTML, err := layoutFiles.ReadFile("templates/layout.html.tmpl")
	if err != nil {
		return nil, fmt.Errorf("read mail HTML layout: %w", err)
	}
	layoutTextSource, err := layoutFiles.ReadFile("templates/layout.txt.tmpl")
	if err != nil {
		return nil, fmt.Errorf("read mail text layout: %w", err)
	}
	layoutText, err := texttemplate.New("layout").Parse(string(layoutTextSource))
	if err != nil {
		return nil, fmt.Errorf("parse mail text layout: %w", err)
	}

	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read mail templates: %w", err)
	}
	catalog := &Catalog{templates: make(map[string]map[Locale]*localizedTemplate), layoutText: layoutText}
	textSources := make(map[string]map[Locale]string)
	for _, entry := range entries {
		fileName := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(fileName, prefix) || !strings.HasSuffix(fileName, templateSuffix) {
			continue
		}
		name, locale, isHTML, parseErr := parseTemplateFileName(strings.TrimPrefix(fileName, prefix))
		if parseErr != nil {
			return nil, fmt.Errorf("mail template %s: %w", fileName, parseErr)
		}
		source, readErr := fs.ReadFile(fsys, fileName)
		if readErr != nil {
			return nil, fmt.Errorf("read mail template %s: %w", fileName, readErr)
		}
		if !isHTML {
			if textSources[name] == nil {
				textSources[name] = make(map[Locale]string)
			}
			textSources[name][locale] = string(source)
			continue
		}
		localized, buildErr := newLocalizedTemplate(string(layoutHTML), string(source))
		if buildErr != nil {
			return nil, fmt.Errorf("mail template %s: %w", fileName, buildErr)
		}
		if catalog.templates[name] == nil {
			catalog.templates[name] = make(map[Locale]*localizedTemplate)
		}
		catalog.templates[name][locale] = localized
	}

	for name, locales := range textSources {
		for locale, source := range locales {
			localized := catalog.templates[name][locale]
			if localized == nil {
				return nil, fmt.Errorf("mail template %s has a %s text template without its HTML template", name, locale)
			}
			text, parseErr := texttemplate.New(name).Option("missingkey=error").Parse(source)
			if parseErr != nil {
				return nil, fmt.Errorf("mail template %s (%s text): %w", name, locale, parseErr)
			}
			if text.Lookup(contentBlock) == nil {
				return nil, fmt.Errorf("mail template %s (%s text) must define %q", name, locale, contentBlock)
			}
			localized.text = text
		}
	}
	for name, locales := range catalog.templates {
		if locales[English] == nil {
			return nil, fmt.Errorf("mail template %s has no %s version to fall back to", name, English)
		}
	}
	return catalog, nil
}

// MustCatalog is NewCatalog for templates embedded in the binary, where a failure is a build
// defect. It panics on error.
func MustCatalog(fsys fs.FS, prefix string) *Catalog {
	catalog, err := NewCatalog(fsys, prefix)
	if err != nil {
		panic(err)
	}
	return catalog
}

func parseTemplateFileName(fileName string) (name string, locale Locale, isHTML bool, err error) {
	var stem string
	switch {
	case strings.HasSuffix(fileName, htmlTemplateSuffix):
		stem, isHTML = strings.TrimSuffix(fileName, htmlTemplateSuffix), true
	case strings.HasSuffix(fileName, textTemplateSuffix):
		stem = strings.TrimSuffix(fileName, textTemplateSuffix)
	default:
		return "", "", false, fmt.Errorf("name must end in %s or %s", htmlTemplateSuffix, textTemplateSuffix)
	}
	name, tag, found := strings.Cut(stem, ".")
	if !found || name == "" {
		return "", "", false, fmt.Errorf("name must be <name>.<locale>%s", htmlTemplateSuffix)
	}
	locale, ok := ParseLocale(tag)
	if !ok || string(locale) != tag {
		return "", "", false, fmt.Errorf("locale %q is not a canonical language tag", tag)
	}
	return name, locale, isHTML, nil
}

func newLocalizedTemplate(layoutHTML, source string) (*localizedTemplate, error) {
	html, err := htmltemplate.New("layout").Option("missingkey=error").Parse(layoutHTML)
	if err != nil {
		return nil, fmt.Errorf("parse HTML layout: %w", err)
	}
	if _, err = html.Parse(source); err != nil {
		return nil, err
	}
	if html.Lookup(contentBlock) == nil {
		return nil, fmt.Errorf("must define %q", contentBlock)
	}
	// The subject is a header, not markup: the same block is executed without HTML escaping.
	plain, err := texttemplate.New("message").Option("missingkey=error").Parse(source)
	if err != nil {
		return nil, err
	}
	if plain.Tree != nil && !parse.IsEmptyTree(plain.Root) {
		// Text outside a block would replace the shared layout.
		return nil, fmt.Errorf("must contain only {{define}} blocks")
	}
	subject := plain.Lookup(subjectBlock)
	if subject == nil {
		return nil, fmt.Errorf("must define %q", subjectBlock)
	}
	return &localizedTemplate{html: html, subject: subject}, nil
}

// Names lists the message names in the catalog.
func (c *Catalog) Names() []string {
	names := make([]string, 0, len(c.templates))
	for name := range c.templates {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Locales lists the locales one message is available in.
func (c *Catalog) Locales(name string) []Locale {
	locales := make([]Locale, 0, len(c.templates[name]))
	for locale := range c.templates[name] {
		locales = append(locales, locale)
	}
	sort.Slice(locales, func(i, j int) bool { return locales[i] < locales[j] })
	return locales
}

// Render executes one message for the first preferred locale it is available in, falling back to
// English. A preference matches its own tag, the Simplified Chinese form of a mainland-style
// Chinese tag, and each shorter prefix ("en-GB" matches "en").
func (c *Catalog) Render(name string, brand Brand, data any, preferences ...Locale) (Content, error) {
	if c == nil {
		return Content{}, fmt.Errorf("mail template %s: catalog is nil", name)
	}
	locales := c.templates[name]
	if locales == nil {
		return Content{}, fmt.Errorf("mail template %s is not in the catalog", name)
	}
	locale, localized := English, locales[English]
selection:
	for _, preference := range preferences {
		for _, candidate := range preference.candidates() {
			if match := locales[candidate]; match != nil {
				locale, localized = candidate, match
				break selection
			}
		}
	}

	values := templateData{Brand: brand, Locale: locale, Data: data}
	var subject bytes.Buffer
	if err := localized.subject.Execute(&subject, values); err != nil {
		return Content{}, fmt.Errorf("render mail template %s subject: %w", name, err)
	}
	values.Subject = strings.Join(strings.Fields(subject.String()), " ")
	if values.Subject == "" {
		return Content{}, fmt.Errorf("mail template %s rendered an empty subject", name)
	}

	var html bytes.Buffer
	if err := localized.html.Execute(&html, values); err != nil {
		return Content{}, fmt.Errorf("render mail template %s: %w", name, err)
	}

	var body bytes.Buffer
	if localized.text != nil {
		if err := localized.text.ExecuteTemplate(&body, contentBlock, values); err != nil {
			return Content{}, fmt.Errorf("render mail template %s text: %w", name, err)
		}
		values.Content = strings.TrimSpace(body.String())
	} else {
		if err := localized.html.ExecuteTemplate(&body, contentBlock, values); err != nil {
			return Content{}, fmt.Errorf("render mail template %s: %w", name, err)
		}
		values.Content = HTMLToText(body.String())
	}
	var text bytes.Buffer
	if err := c.layoutText.Execute(&text, values); err != nil {
		return Content{}, fmt.Errorf("render mail template %s text layout: %w", name, err)
	}

	return Content{
		Subject: values.Subject,
		HTML:    html.String(),
		Text:    strings.TrimSpace(text.String()) + "\n",
		Locale:  locale,
	}, nil
}

// absoluteHTTPURL reports whether value is an absolute http or https URL.
func absoluteHTTPURL(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && parsed.Host != "" && (parsed.Scheme == "http" || parsed.Scheme == "https")
}
