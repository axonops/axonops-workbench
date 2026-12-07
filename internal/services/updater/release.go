package updater

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxNotesBytes caps the release notes handed to the page.
	MaxNotesBytes = 16 << 10
	// maxNotesInput bounds the text the cleaning rules look at.
	maxNotesInput = 128 << 10
	// MaxAssets caps the asset list; the project ships about a dozen files.
	MaxAssets = 64
	// maxAssetSize is far above any installer.
	maxAssetSize = 1 << 40
)

// mdTarget is the (address) of a Markdown link, with one level of
// parentheses inside it.
const mdTarget = `\((?:[^()\n]|\([^()\n]*\))*\)`

var (
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlTag     = regexp.MustCompile(`</?[A-Za-z][^<>\n]{0,200}>`)
	mdImage     = regexp.MustCompile(`!\[[^\]\n]*\]` + mdTarget)
	mdLink      = regexp.MustCompile(`\[([^\]\n]*)\]` + mdTarget)
	blankRuns   = regexp.MustCompile(`\n{3,}`)
	// assetName is what a file of a release is called here: letters, digits
	// and . _ + ~ -, starting with a letter or digit.
	assetName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+~-]{0,127}$`)
)

// sanitiseNotes turns the body of a release into plain text for the page:
// markup that could carry a link or a script is removed (HTML comments and
// tags, images, the address of a Markdown link, which leaves its text), control
// and invisible formatting characters are dropped, and the result is cut to
// MaxNotesBytes at a character boundary. Line breaks and the Markdown that is
// only punctuation (headings, bullets) are kept; the page shows the text as
// text and never as HTML.
func sanitiseNotes(body string) string {
	if len(body) > maxNotesInput {
		body = body[:maxNotesInput]
	}
	body = strings.ToValidUTF8(body, "")
	body = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(body)
	body = htmlComment.ReplaceAllString(body, "")
	body = htmlTag.ReplaceAllString(body, "")
	body = mdImage.ReplaceAllString(body, "")
	body = mdLink.ReplaceAllString(body, "$1")
	body = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == ' ', r == ' ':
			return -1
		}
		return r
	}, body)
	body = blankRuns.ReplaceAllString(body, "\n\n")
	body = strings.TrimSpace(body)
	if len(body) > MaxNotesBytes {
		cut := MaxNotesBytes
		for cut > 0 && !utf8.RuneStart(body[cut]) {
			cut--
		}
		body = strings.TrimSpace(body[:cut])
	}
	return body
}

// cleanAssets lists the files of a release the page may offer. The link of
// each is built here from the tag, which the caller has checked as a version,
// and the file name; the address in the answer is not used. A file with an
// odd name or size is left out, and so is anything past MaxAssets.
func cleanAssets(tag string, in []releaseAsset) []Asset {
	out := make([]Asset, 0, len(in))
	for _, a := range in {
		if len(out) >= MaxAssets {
			break
		}
		if !assetName.MatchString(a.Name) || strings.Contains(a.Name, "..") || a.Size < 0 || a.Size > maxAssetSize {
			continue
		}
		out = append(out, Asset{Name: a.Name, Size: a.Size, URL: downloadBase + url.PathEscape(tag) + "/" + url.PathEscape(a.Name)})
	}
	return out
}
