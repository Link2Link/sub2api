//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompareVersionsForkSuffix(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.2.26", "0.2.26", 0},
		{"v0.2.26", "0.2.26", 0},
		{"0.2.26", "0.2.27", -1},
		{"0.2.26", "0.3.0", -1},
		// fork releases sit on top of the upstream version they are based on
		{"0.2.26", "0.2.26-link.1", -1},
		{"0.2.26-link.1", "0.2.26-link.2", -1},
		{"0.2.26-link.2", "0.2.26-link.10", -1},
		{"0.2.26-link.9", "0.2.27", -1},
		{"0.2.26-link.9", "0.2.27-link.1", -1},
		{"v0.2.26-link.1", "0.2.26-link.1", 0},
		{"0.2.26-link.1+build.5", "0.2.26-link.1", 0},
		// other suffixes keep semver pre-release semantics
		{"0.2.27-rc.1", "0.2.27", -1},
		{"0.2.27-rc.1", "0.2.27-rc.2", -1},
		{"0.2.27-rc.1", "0.2.27-link.1", -1},
		{"0.2.26-link.3", "0.2.27-rc.1", -1},
		{"0.2.27-1", "0.2.27-alpha", -1},
	}
	for _, tc := range cases {
		require.Equalf(t, tc.want, compareVersions(tc.a, tc.b), "compareVersions(%q, %q)", tc.a, tc.b)
		require.Equalf(t, -tc.want, compareVersions(tc.b, tc.a), "compareVersions(%q, %q)", tc.b, tc.a)
	}
}

func TestUpdateServiceCheckUpdateForkReleases(t *testing.T) {
	check := func(current, latestTag string) *UpdateInfo {
		svc := NewUpdateService(
			&updateServiceCacheStub{},
			&updateServiceGitHubClientStub{release: &GitHubRelease{TagName: latestTag}},
			current,
			"release",
		)
		info, err := svc.CheckUpdate(context.Background(), true)
		require.NoError(t, err)
		return info
	}

	info := check("0.2.26-link.1", "v0.2.26-link.2")
	require.True(t, info.HasUpdate)
	require.Equal(t, "0.2.26-link.2", info.LatestVersion)

	require.False(t, check("0.2.26-link.2", "v0.2.26-link.2").HasUpdate)
	require.False(t, check("0.2.26-link.10", "v0.2.26-link.9").HasUpdate)
	// an upstream build switches to the first fork release built on the same version
	require.True(t, check("0.2.26", "v0.2.26-link.1").HasUpdate)
}

func TestUpdateServiceListRollbackVersionsForkReleases(t *testing.T) {
	releases := []*GitHubRelease{
		{TagName: "v0.2.26-link.4"}, // newer than current: excluded
		{TagName: "v0.2.26-link.3"}, // current: excluded
		{TagName: "v0.2.26-link.1"},
		{TagName: "v0.2.26-link.2"},
		{TagName: "v0.2.25-link.10"},
		{TagName: "v0.2.25-link.9"}, // beyond cap of 3: excluded
	}
	svc := newRollbackTestService("0.2.26-link.3", releases)

	versions, err := svc.ListRollbackVersions(context.Background())

	require.NoError(t, err)
	require.Len(t, versions, 3)
	require.Equal(t, "0.2.26-link.2", versions[0].Version)
	require.Equal(t, "0.2.26-link.1", versions[1].Version)
	require.Equal(t, "0.2.25-link.10", versions[2].Version)
}

type forkRepoRecordingClient struct {
	updateServiceGitHubClientStub
	repos []string
}

func (c *forkRepoRecordingClient) FetchLatestRelease(ctx context.Context, repo string) (*GitHubRelease, error) {
	c.repos = append(c.repos, repo)
	return c.updateServiceGitHubClientStub.FetchLatestRelease(ctx, repo)
}

func (c *forkRepoRecordingClient) FetchRecentReleases(ctx context.Context, repo string, perPage int) ([]*GitHubRelease, error) {
	c.repos = append(c.repos, repo)
	return c.updateServiceGitHubClientStub.FetchRecentReleases(ctx, repo, perPage)
}

func TestUpdateServiceUsesForkRepository(t *testing.T) {
	client := &forkRepoRecordingClient{
		updateServiceGitHubClientStub: updateServiceGitHubClientStub{release: &GitHubRelease{TagName: "v0.2.26-link.1"}},
	}
	svc := NewUpdateService(&updateServiceCacheStub{}, client, "0.2.26-link.1", "release")

	_, err := svc.CheckUpdate(context.Background(), true)
	require.NoError(t, err)
	_, err = svc.ListRollbackVersions(context.Background())
	require.NoError(t, err)

	require.Equal(t, []string{"Link2Link/sub2api", "Link2Link/sub2api"}, client.repos)
}
