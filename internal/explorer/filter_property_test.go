package explorer

import (
	"reflect"
	"strings"
	"testing"

	"github.com/adewale/olsen/internal/query"
)

// FuzzFilterRemoval checks the full state after following a removal link:
// only the named selection disappears, pagination starts over, and sibling
// values survive URL escaping. The two UI controls must produce the same URL.
func FuzzFilterRemoval(f *testing.F) {
	f.Add(uint16(1899), "RF 24-70", "Canon")
	f.Add(uint16(9999), "A/B & ƒ+?", "M+1")
	f.Add(uint16(0), "", "")
	s := &Server{urlMapper: query.NewURLMapper()}
	builder := query.NewFacetURLBuilder(s.urlMapper)
	f.Fuzz(func(t *testing.T, y uint16, lens, camera string) {
		if lens == "Prime" {
			return
		} // Need two distinct lens selections.
		year := int(y) % 10000
		p := query.QueryParams{
			Year: &year, ColourName: []string{"blue", "red"}, LensModel: []string{"Prime", lens},
			CameraMake: []string{camera}, Limit: 7, Offset: 14, SortOrder: "asc",
		}
		facets := &query.FacetCollection{
			ColourName: &query.Facet{Values: []query.FacetValue{{Value: "red", Selected: true}}},
			Lens:       &query.Facet{Values: []query.FacetValue{{Value: "Prime", Selected: true}}},
		}
		builder.BuildURLsForFacets(facets, p)
		checked := 0
		for _, chip := range s.buildActiveFilters(p) {
			want := p
			want.Offset = 0
			var facet *query.Facet
			switch {
			case chip.Type == "color" && chip.Label == "Red":
				want.ColourName = []string{"blue"}
				facet = facets.ColourName
			case chip.Type == "lens" && chip.Label == "Prime":
				want.LensModel = []string{lens}
				facet = facets.Lens
			default:
				continue
			}
			if facet.Values[0].URL != chip.RemoveURL {
				t.Fatalf("facet %q and chip %q disagree", facet.Values[0].URL, chip.RemoveURL)
			}
			path, raw, _ := strings.Cut(chip.RemoveURL, "?")
			got, err := s.urlMapper.ParsePath(path, raw)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("removing %q: URL %q parsed to %+v (%v), want %+v", chip.Label, chip.RemoveURL, got, err, want)
			}
			checked++
		}
		if checked != 2 {
			t.Fatalf("checked %d removals, want both colour and lens", checked)
		}
	})
}
