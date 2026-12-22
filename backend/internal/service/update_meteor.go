package service

import (
	"context"
	"regexp"
	"sync"
	"time"
)

const (
	meteorDistribution        = "meteor"
	meteorGitHubRepo          = "Meteor21c/sub2api"
	meteorVersionCheckTimeout = 5 * time.Second
	meteorReleasePageSize     = 30
)

// Set only by the Meteor image workflow. The upstream updater remains the
// default for official release and source builds.
var updateDistribution string

var stableReleaseTag = regexp.MustCompile(`^(?:meteor-)?v?([0-9]+\.[0-9]+\.[0-9]+)$`)

func (s *UpdateService) checkMeteorUpdate(ctx context.Context, force bool) *UpdateInfo {
	cached, _ := s.getFromCache(ctx)
	if !force && cached != nil {
		return cached
	}

	info := &UpdateInfo{
		CurrentVersion:      s.currentVersion,
		BuildType:           s.buildType,
		Distribution:        meteorDistribution,
		MeteorReleaseStatus: "unavailable",
	}
	checkCtx, cancel := context.WithTimeout(ctx, meteorVersionCheckTimeout)
	defer cancel()

	var releases []*GitHubRelease
	var upstream *GitHubRelease
	var meteorErr, upstreamErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		releases, meteorErr = s.githubClient.FetchRecentReleases(checkCtx, meteorGitHubRepo, meteorReleasePageSize)
	}()
	go func() {
		defer wg.Done()
		upstream, upstreamErr = s.githubClient.FetchLatestRelease(checkCtx, githubRepo)
	}()
	wg.Wait()

	if meteorErr == nil {
		info.MeteorReleaseStatus = "unpublished"
		if release, version := latestMeteorRelease(releases); release != nil {
			info.MeteorReleaseStatus = "published"
			info.LatestVersion = version
			info.ReleaseInfo = &ReleaseInfo{
				Name:        release.Name,
				PublishedAt: release.PublishedAt,
				HTMLURL:     "https://github.com/" + meteorGitHubRepo + "/releases/tag/" + release.TagName,
			}
		}
	} else if cached != nil {
		info.MeteorReleaseStatus = cached.MeteorReleaseStatus
		info.LatestVersion = cached.LatestVersion
		info.ReleaseInfo = cached.ReleaseInfo
		info.Cached = true
	}

	if upstreamErr == nil && upstream != nil && !upstream.Draft && !upstream.Prerelease {
		info.UpstreamLatestVersion = releaseTagVersion(upstream.TagName)
	}
	if info.UpstreamLatestVersion == "" && cached != nil {
		info.UpstreamLatestVersion = cached.UpstreamLatestVersion
		info.Cached = true
	}
	info.HasUpdate = info.LatestVersion != "" && compareVersions(s.currentVersion, info.LatestVersion) < 0
	if meteorErr == nil && info.UpstreamLatestVersion != "" && !info.Cached {
		s.saveToCache(ctx, info)
	}
	return info
}

func latestMeteorRelease(releases []*GitHubRelease) (*GitHubRelease, string) {
	var latest *GitHubRelease
	latestVersion := ""
	for _, release := range releases {
		if release == nil || release.Prerelease || release.Draft {
			continue
		}
		version := releaseTagVersion(release.TagName)
		if version != "" && (latest == nil || compareVersions(version, latestVersion) > 0) {
			latest, latestVersion = release, version
		}
	}
	return latest, latestVersion
}

func releaseTagVersion(tag string) string {
	parts := stableReleaseTag.FindStringSubmatch(tag)
	if len(parts) != 2 {
		return ""
	}
	return parts[1]
}
