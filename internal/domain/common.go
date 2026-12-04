package domain

// DropdownOption represents standard label/id dropdown responses consumed by ERP & Web.
type DropdownOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// ListResult matches paginated `{dataList, rowCount}` (or `total`) structures used by frontend tables/catalogs.
type ListResult[T any] struct {
	DataList []T `json:"dataList"`
	RowCount int `json:"rowCount"`
	Total    int `json:"total"`
}
