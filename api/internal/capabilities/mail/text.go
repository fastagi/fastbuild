package mail

import (
	"html"
	"strings"
)

// HTMLToText derives a readable plain-text body from an HTML fragment: block elements become
// paragraphs, list items become dashes, a link keeps its address in parentheses, and markup,
// scripts, and styles are dropped. It is a fallback for messages without a paired text template,
// not a general HTML renderer.
func HTMLToText(source string) string {
	var (
		out      strings.Builder
		href     string
		linkText strings.Builder
		inLink   bool
		skip     string
	)
	write := func(value string) {
		if inLink {
			linkText.WriteString(value)
		}
		out.WriteString(value)
	}
	for len(source) > 0 {
		start := strings.IndexByte(source, '<')
		if start < 0 {
			start = len(source)
		}
		if start > 0 {
			if skip == "" {
				write(collapseSpace(html.UnescapeString(source[:start])))
			}
			source = source[start:]
			continue
		}
		if strings.HasPrefix(source, "<!--") {
			end := strings.Index(source, "-->")
			if end < 0 {
				break
			}
			source = source[end+3:]
			continue
		}
		end := strings.IndexByte(source, '>')
		if end < 0 {
			break
		}
		tag := source[1:end]
		source = source[end+1:]
		closing := strings.HasPrefix(tag, "/")
		name := tagName(strings.TrimPrefix(tag, "/"))
		if skip != "" {
			if closing && name == skip {
				skip = ""
			}
			continue
		}
		switch name {
		case "script", "style", "head", "title":
			if !closing && !strings.HasSuffix(tag, "/") {
				skip = name
			}
		case "br":
			write("\n")
		case "hr":
			write("\n\n")
		case "li":
			if !closing {
				write("\n- ")
			}
		case "p", "div", "h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "table", "tr", "blockquote", "pre":
			write("\n\n")
		case "a":
			if closing {
				if inLink {
					inLink = false
					label := strings.TrimSpace(linkText.String())
					target := strings.TrimPrefix(href, "mailto:")
					if href != "" && target != label {
						out.WriteString(" (" + target + ")")
					}
				}
			} else {
				href = html.UnescapeString(attributeValue(tag, "href"))
				if !absoluteHTTPURL(href) && !strings.HasPrefix(href, "mailto:") {
					href = ""
				}
				inLink = true
				linkText.Reset()
			}
		}
	}
	return tidyText(out.String())
}

func tagName(tag string) string {
	end := strings.IndexAny(tag, " \t\r\n/")
	if end >= 0 {
		tag = tag[:end]
	}
	return strings.ToLower(tag)
}

// attributeValue reads one quoted attribute from the inside of a start tag.
func attributeValue(tag, name string) string {
	lower := strings.ToLower(tag)
	for offset := 0; ; {
		index := strings.Index(lower[offset:], name+"=")
		if index < 0 {
			return ""
		}
		index += offset
		offset = index + len(name) + 1
		if index > 0 && !strings.ContainsRune(" \t\r\n", rune(lower[index-1])) {
			continue
		}
		rest := tag[offset:]
		if rest == "" {
			return ""
		}
		if quote := rest[0]; quote == '"' || quote == '\'' {
			if end := strings.IndexByte(rest[1:], quote); end >= 0 {
				return rest[1 : 1+end]
			}
			return ""
		}
		if end := strings.IndexAny(rest, " \t\r\n"); end >= 0 {
			return rest[:end]
		}
		return rest
	}
}

// collapseSpace folds every run of white space into one space, as a browser does.
func collapseSpace(value string) string {
	if value == "" {
		return ""
	}
	fields := strings.Fields(value)
	collapsed := strings.Join(fields, " ")
	if collapsed == "" {
		return " "
	}
	if isSpace(value[0]) {
		collapsed = " " + collapsed
	}
	if isSpace(value[len(value)-1]) {
		collapsed += " "
	}
	return collapsed
}

func isSpace(char byte) bool {
	return char == ' ' || char == '\t' || char == '\r' || char == '\n'
}

// tidyText trims each line and allows at most one blank line between paragraphs.
func tidyText(value string) string {
	lines := strings.Split(value, "\n")
	tidy := make([]string, 0, len(lines))
	blank := true
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			if blank {
				continue
			}
			blank = true
		} else {
			blank = false
		}
		tidy = append(tidy, line)
	}
	return strings.TrimSpace(strings.Join(tidy, "\n"))
}
