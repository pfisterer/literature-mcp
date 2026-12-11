package sources

import (
	"context"
	"net/http"
	"strings"

	"github.com/pfisterer/literature-mcp/internal/bibtex"
	"github.com/pfisterer/literature-mcp/internal/textmatch"
	"github.com/pfisterer/literature-mcp/internal/upstream"
)

func foldFamily(s string) string { return textmatch.Fold(s) }

// DOIOrg asks the DOI resolver for BibTeX by content negotiation; the registration agency (Crossref, DataCite, mEDRA) answers.
type DOIOrg struct {
	C    *upstream.Client
	Base string // default https://doi.org
}

// BibTeX is the record of doi as one formatted entry with a normalised key (krizhevsky2017imagenet); found is false when the DOI is not registered.
func (d *DOIOrg) BibTeX(ctx context.Context, doi string) (entry string, key string, found bool, err error) {
	base := "https://doi.org"
	if d.Base != "" {
		base = strings.TrimRight(d.Base, "/")
	}
	res, err := d.C.Get(ctx, upstream.Request{Upstream: "doi", URL: base + "/" + escapeDOI(doi), Accept: "application/x-bibtex"})
	if err != nil {
		return "", "", false, err
	}
	if res.Status == http.StatusNotFound {
		return "", "", false, nil
	}
	if res.Status != http.StatusOK {
		return "", "", false, &upstream.Error{Upstream: "doi", Status: res.Status, Msg: "no BibTeX for this DOI"}
	}
	entries, _ := bibtex.Parse(string(res.Body))
	if len(entries) == 0 {
		return "", "", false, &upstream.Error{Upstream: "doi", Msg: "the answer was not BibTeX"}
	}
	e := Normalize(entries[0], doi)
	return bibtex.Format(e), e.Key, true, nil
}

// Normalize gives an entry from a resolver the key of bibtex.CiteKey, the DOI in lowercase and en dashes in pages as --, and drops the url when it is only the DOI again.
func Normalize(e bibtex.Entry, doi string) bibtex.Entry {
	e.Key = bibtex.CiteKey(e)
	var fields []bibtex.Field
	for _, f := range e.Fields {
		switch f.Name {
		case "doi":
			f.Value = doi
		case "pages":
			f.Value = strings.NewReplacer("–", "--", "—", "--").Replace(f.Value)
		case "url":
			if NormalizeDOI(f.Value) == doi {
				continue
			}
		}
		fields = append(fields, f)
	}
	e.Fields = fields
	if e.Get("doi") == "" {
		e.Set("doi", doi)
	}
	return e
}
