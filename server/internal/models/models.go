package models

import "time"

type MediaFile struct {
	Name         string    `json:"name"`
	Path         string    `json:"path"`
	RelativePath string    `json:"relative_path"`
	Size         int64     `json:"size"`
	ModifiedTime time.Time `json:"modified_time"`
	MediaType    string    `json:"media_type"`
	Extension    string    `json:"extension"`
}

type Dashboard struct {
	Texts        int         `json:"texts"`
	Images       int         `json:"images"`
	Videos       int         `json:"videos"`
	RecentVideos []MediaFile `json:"recent_videos"`
}

type Folder struct {
	Name         string    `json:"name"`
	Path         string    `json:"path"`
	RelativePath string    `json:"relative_path"`
	IsRoot       bool      `json:"is_root"`
	ModifiedTime time.Time `json:"modified_time"`
}

type BrowseResult struct {
	CurrentPath string      `json:"current_path"`
	Folders     []Folder    `json:"folders"`
	Files       []MediaFile `json:"files"`
	// HasMore is set when a page_size was requested and more files remain
	// beyond the returned page (drives clients' load-more loops).
	HasMore bool `json:"has_more,omitempty"`
}

type PaginatedMediaFiles struct {
	Items    []MediaFile `json:"items"`
	Total    int         `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"page_size"`
	HasMore  bool        `json:"has_more"`
}

type SearchResult struct {
	Query   string      `json:"query"`
	Folders []Folder    `json:"folders"`
	Files   []MediaFile `json:"files"`
}

type FileTag struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type TagsData struct {
	Tags         []FileTag         `json:"tags"`
	Associations []FileAssociation `json:"associations"`
}

type FileAssociation struct {
	FilePath string `json:"file_path"`
	TagID    string `json:"tag_id"`
}
