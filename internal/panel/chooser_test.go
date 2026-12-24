package panel

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A face belongs to an option by its place, so none may be missing.
func TestAChooserHasAFaceForEachOption(t *testing.T) {
	t.Parallel()
	views, err := loadViews()
	require.NoError(t, err)
	var out strings.Builder
	require.NoError(t, views["gallery"].ExecuteTemplate(&out, "chooser", chooser{
		Name: "who", Label: "Who", Post: "/x", CSRF: "secret", Fields: map[string]string{"task": `7"><b>`},
		Groups: []chooserGroup{
			{Options: []chooserOption{{Label: "Nobody"}}},
			{Label: "People", Options: []chooserOption{{Value: "a", Label: "<i>Ann</i>", Note: `"><i>`, Face: avatar("person", "Ann"), Current: true}, {Value: "b", Label: "Bo", Face: avatar("person", "Bo")}}},
		},
	}))
	html := out.String()
	_, faces, _ := strings.Cut(html, "<template>")
	require.Equal(t, strings.Count(html, "<option"), strings.Count(faces, "<span>"))
	require.Contains(t, html, `name="csrf" value="secret"`)
	require.NotContains(t, html, "<b>")
	require.NotContains(t, html, "<i>")
}
