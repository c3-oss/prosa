package panel

import (
	"net/url"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

func TestAModelStaysWithItsAgent(t *testing.T) {
	m := &prosav1.Machine{DeviceId: "dev-1", Name: "Workshop", Folders: []*prosav1.MachineFolder{{Path: "/w/shop", Name: "shop", Git: true}}, Agents: []*prosav1.MachineAgent{
		{Name: "codex", Models: []string{"gpt-shared"}}, {Name: "grok-build", Models: []string{"gpt-shared", "grok-code"}},
	}}
	for _, tc := range []struct {
		agent, model, of string
		stays            bool
	}{
		{"codex", "gpt-special", "codex", true},
		{"grok-build", "gpt-special", "codex", false},
		{"codex", "grok-special", "grok-build", false},
		{"grok-build", "gpt-shared", "codex", true}, // it has that one too
	} {
		form := url.Values{"project": {"dev-1|/w/shop"}, "agent": {tc.agent}, "model": {tc.model}, "model_of": {tc.of}}
		c := newComposer(i18n.English, form, []*prosav1.Machine{m}, nil, nil)
		require.Equal(t, tc.agent, c.Agent())
		at := slices.IndexFunc(c.Models, func(o option) bool { return o.Value == tc.model })
		require.Equal(t, tc.stays, at >= 0 && c.Models[at].Selected, "%s with %s", tc.agent, tc.model)
	}
}
