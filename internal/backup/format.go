package backup

import "time"

const (
	Format  = "github.com/bitdlv/tool/mysql-table-backup"
	Version = 2
)

type Header struct {
	Type         string    `json:"type"`
	Format       string    `json:"format"`
	Version      int       `json:"version"`
	CreatedAt    time.Time `json:"created_at"`
	Database     string    `json:"database"`
	Table        string    `json:"table"`
	Engine       string    `json:"engine"`
	CreateSQL    string    `json:"create_sql"`
	Columns      []string  `json:"columns"`
	ExpectedRows int64     `json:"expected_rows"`
}

type Cell struct {
	Null bool   `json:"null,omitempty"`
	Data string `json:"data,omitempty"` // base64-encoded bytes returned by the MySQL driver
}

type Row struct {
	Type   string `json:"type"`
	Values []Cell `json:"values"`
}

type Footer struct {
	Type      string `json:"type"`
	Rows      int64  `json:"rows"`
	Algorithm string `json:"algorithm"`
	Checksum  string `json:"checksum"`
}

type Summary struct {
	Path     string
	Database string
	Table    string
	Rows     int64
}
