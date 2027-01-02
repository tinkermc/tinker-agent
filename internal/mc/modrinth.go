package mc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const modrinthAPI = "https://api.modrinth.com/v2"

type modrinthVersionResponse struct {
	ID            string               `json:"id"`
	ProjectID     string               `json:"project_id"`
	VersionNumber string               `json:"version_number"`
	GameVersions  []string             `json:"game_versions"`
	Loaders       []string             `json:"loaders"`
	DatePublished time.Time            `json:"date_published"`
	Files         []modrinthFileInfo   `json:"files"`
	Dependencies  []modrinthDependency `json:"dependencies"`
}

type modrinthDependency struct {
	VersionID      string `json:"version_id"`
	ProjectID      string `json:"project_id"`
	DependencyType string `json:"dependency_type"`
}

type modrinthFileInfo struct {
	Filename string `json:"filename"`
	URL      string `json:"url"`
	Primary  bool   `json:"primary"`
	Hashes   struct {
		SHA512 string `json:"sha512"`
	} `json:"hashes"`
}

type modrinthProjectResponse struct {
	ID          string `json:"id"`
	Slug        string `json:"slug"`
	ProjectType string `json:"project_type"`
	Title       string `json:"title"`
	Description string `json:"description"`
	IconURL     string `json:"icon_url"`
	Team        string `json:"team"`
	Updated     string `json:"updated"`
}

type modrinthUserResponse struct {
	Username string `json:"username"`
	Name     string `json:"name"`
}

type modrinthTeamMemberResponse struct {
	Role string `json:"role"`
	User struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	} `json:"user"`
}

type modMetadata struct {
	ProjectID     string    `json:"project_id"`
	VersionID     string    `json:"version_id"`
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	SourceURL     string    `json:"source_url"`
	IconURL       string    `json:"icon_url"`
	IconFile      string    `json:"icon_file"`
	JarFilename   string    `json:"jar_filename"`
	JarSHA512     string    `json:"jar_sha512"`
	DownloadURL   string    `json:"download_url,omitempty"`
	Version       string    `json:"version"`
	IsLatest      bool      `json:"is_latest"`
	Author        string    `json:"author"`
	AuthorURL     string    `json:"author_url"`
	ProjectUpdate string    `json:"project_updated"`
	LastChecked   time.Time `json:"last_checked"`
}

func fetchModrinthVersionByID(ctx context.Context, versionID string) (modrinthVersionResponse, error) {
	var version modrinthVersionResponse
	if !validIDRegex.MatchString(versionID) {
		return version, fmt.Errorf("invalid Modrinth version ID")
	}

	endpoint := modrinthAPI + "/version/" + url.PathEscape(versionID)
	if err := getJSON(ctx, endpoint, &version); err != nil {
		return version, fmt.Errorf("fetch Modrinth version: %w", err)
	}
	if version.ID != versionID {
		return version, fmt.Errorf("Modrinth returned a different version")
	}
	if !validIDRegex.MatchString(version.ProjectID) {
		return version, fmt.Errorf("Modrinth version has an invalid project ID")
	}
	if len(version.Files) == 0 {
		return version, fmt.Errorf("Modrinth version has no downloadable files")
	}
	return version, nil
}

func fetchModrinthVersion(ctx context.Context, projectID, versionID string) (modrinthVersionResponse, error) {
	var version modrinthVersionResponse
	if !validIDRegex.MatchString(projectID) || !validIDRegex.MatchString(versionID) {
		return version, fmt.Errorf("invalid Modrinth project or version ID")
	}
	version, err := fetchModrinthVersionByID(ctx, versionID)
	if err != nil {
		return version, err
	}
	if version.ProjectID != projectID {
		return version, fmt.Errorf("Modrinth version does not belong to the requested project")
	}
	return version, nil
}

func fetchModrinthMetadata(ctx context.Context, projectID, versionID, minecraftVersion, loader string) (modMetadata, modrinthVersionResponse, error) {
	version, err := fetchModrinthVersion(ctx, projectID, versionID)
	if err != nil {
		return modMetadata{}, modrinthVersionResponse{}, err
	}
	metadata, err := fetchModrinthMetadataFromVersion(ctx, projectID, version, minecraftVersion, loader)
	if err != nil {
		return modMetadata{}, modrinthVersionResponse{}, err
	}
	return metadata, version, nil
}

func fetchModrinthMetadataFromVersion(ctx context.Context, projectID string, version modrinthVersionResponse, minecraftVersion, loader string) (modMetadata, error) {
	if version.ProjectID != projectID {
		return modMetadata{}, fmt.Errorf("Modrinth version does not belong to the requested project")
	}
	if !containsString(version.GameVersions, minecraftVersion) || !containsString(version.Loaders, loader) {
		return modMetadata{}, fmt.Errorf("%w: this mod version is not compatible with %s on %s", ErrBadVersion, minecraftVersion, loader)
	}

	var project modrinthProjectResponse
	projectURL := modrinthAPI + "/project/" + url.PathEscape(projectID)
	if err := getJSON(ctx, projectURL, &project); err != nil {
		return modMetadata{}, fmt.Errorf("fetch Modrinth project: %w", err)
	}
	if project.ID != projectID || project.ProjectType != "mod" {
		return modMetadata{}, fmt.Errorf("%w: the selected Modrinth project is not a mod", ErrBadType)
	}

	var team []modrinthTeamMemberResponse
	teamURL := modrinthAPI + "/team/" + url.PathEscape(project.Team) + "/members"
	if project.Team != "" {
		if err := getJSON(ctx, teamURL, &team); err != nil {
			return modMetadata{}, fmt.Errorf("fetch Modrinth project team: %w", err)
		}
	}
	var authorID, authorUsername string
	for _, member := range team {
		if strings.EqualFold(member.Role, "owner") {
			authorID, authorUsername = member.User.ID, member.User.Username
			break
		}
	}
	if authorID == "" && len(team) > 0 {
		authorID, authorUsername = team[0].User.ID, team[0].User.Username
	}
	var author modrinthUserResponse
	if authorID != "" {
		authorEndpoint := modrinthAPI + "/user/" + url.PathEscape(authorID)
		if err := getJSON(ctx, authorEndpoint, &author); err != nil {
			return modMetadata{}, fmt.Errorf("fetch Modrinth author: %w", err)
		}
	}
	if author.Username == "" {
		author.Username = authorUsername
	}
	authorName := author.Name
	if authorName == "" {
		authorName = author.Username
	}

	latestID, err := fetchLatestCompatibleVersion(ctx, projectID, minecraftVersion, loader)
	if err != nil {
		return modMetadata{}, err
	}
	slug := project.Slug
	if slug == "" {
		slug = projectID
	}
	authorProfileURL := ""
	if author.Username != "" {
		authorProfileURL = "https://modrinth.com/user/" + url.PathEscape(author.Username)
	}

	return modMetadata{
		ProjectID:     projectID,
		VersionID:     version.ID,
		Name:          project.Title,
		Description:   project.Description,
		SourceURL:     "https://modrinth.com/mod/" + url.PathEscape(slug),
		IconURL:       project.IconURL,
		Version:       version.VersionNumber,
		IsLatest:      version.ID == latestID,
		Author:        authorName,
		AuthorURL:     authorProfileURL,
		ProjectUpdate: project.Updated,
		LastChecked:   time.Now(),
	}, nil
}

func fetchLatestCompatibleVersion(ctx context.Context, projectID, minecraftVersion, loader string) (string, error) {
	gameVersions, err := json.Marshal([]string{minecraftVersion})
	if err != nil {
		return "", err
	}
	loaders, err := json.Marshal([]string{loader})
	if err != nil {
		return "", err
	}
	query := url.Values{}
	query.Set("game_versions", string(gameVersions))
	query.Set("loaders", string(loaders))
	endpoint := modrinthAPI + "/project/" + url.PathEscape(projectID) + "/version?" + query.Encode()

	var versions []modrinthVersionResponse
	if err := getJSON(ctx, endpoint, &versions); err != nil {
		return "", fmt.Errorf("fetch compatible Modrinth versions: %w", err)
	}
	var latest modrinthVersionResponse
	for _, version := range versions {
		if !containsString(version.GameVersions, minecraftVersion) || !containsString(version.Loaders, loader) {
			continue
		}
		if latest.ID == "" || version.DatePublished.After(latest.DatePublished) {
			latest = version
		}
	}
	if latest.ID == "" {
		return "", fmt.Errorf("%w: Modrinth has no compatible versions", ErrBadVersion)
	}
	return latest.ID, nil
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
