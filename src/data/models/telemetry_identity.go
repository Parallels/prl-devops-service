package models

// TelemetryIdentity is the single row that holds the anonymous install id used
// by telemetry. It is generated once, the first time it is needed, and shared by
// every replica that uses the same database, so a deployment keeps the same
// telemetry user when its pods move between nodes or are redeployed. The value is
// random and never leaves the service unhashed.
type TelemetryIdentity struct {
	ID        int64  `json:"id" gorm:"primaryKey"`
	InstallID string `json:"install_id"`
	CreatedAt string `json:"created_at"`
	*DbRecord `json:"db_record" gorm:"-:all"`
}

// TableName pins the table name so the hand-written SQL in telemetry and
// AutoMigrate cannot drift apart.
func (TelemetryIdentity) TableName() string { return "telemetry_identity" }
