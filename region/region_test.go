package region

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseRegionGroupReadsPortFromName(t *testing.T) {
	// The group name is the only place a region's port is recorded, so parsing it
	// correctly is what lets the console map a group back to a listener.
	cases := []struct {
		name       string
		wantRegion string
		wantPort   int
		wantOK     bool
	}{
		{name: "region-US-7901", wantRegion: "US", wantPort: 7901, wantOK: true},
		{name: "region-HK-7903", wantRegion: "HK", wantPort: 7903, wantOK: true},
		{name: "region-SG-7904", wantRegion: "SG", wantPort: 7904, wantOK: true},
		// A group without a port is still a region; the caller falls back to the
		// listener's own port.
		{name: "region-US", wantRegion: "US", wantPort: 0, wantOK: true},
		// A non-numeric suffix must not be mistaken for a port.
		{name: "region-US-fast", wantRegion: "US-fast", wantPort: 0, wantOK: true},
		// Not a region group at all.
		{name: "auto select", wantOK: false},
		{name: "DIRECT", wantOK: false},
		{name: "REGION-US-7901", wantOK: false},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			gotRegion, gotPort, gotOK := parseRegionGroup(testCase.name)
			assert.Equal(t, testCase.wantOK, gotOK)
			if !testCase.wantOK {
				return
			}
			assert.Equal(t, testCase.wantRegion, gotRegion)
			assert.Equal(t, testCase.wantPort, gotPort)
		})
	}
}

func TestHostFromURLBuildsDialableAddress(t *testing.T) {
	// The health target is a URL but a dialer needs host:port, and getting this
	// wrong makes every health check fail against a valid node.
	cases := []struct {
		url  string
		want string
	}{
		{url: "http://www.gstatic.com/generate_204", want: "www.gstatic.com:80"},
		{url: "https://api.openai.com/v1/models", want: "api.openai.com:443"},
		{url: "http://example.com:8080/path", want: "example.com:8080"},
		{url: "https://example.com?query=1", want: "example.com:443"},
	}
	for _, testCase := range cases {
		t.Run(testCase.url, func(t *testing.T) {
			assert.Equal(t, testCase.want, hostFromURL(testCase.url))
		})
	}
}

func TestDialableMembersDropsUnbuildableNodes(t *testing.T) {
	// A subscription carries node types this kernel cannot dial. A region must
	// silently shrink to its usable members instead of failing at dial time.
	registry := newTestRegistry(t, "good-1", "good-2")
	members := dialableMembers([]string{"good-1", "missing", "good-2"}, registry)
	require.Len(t, members, 2)
	assert.Equal(t, []string{"good-1", "good-2"}, members)
}
