package handler

import (
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"

	"qianfilm/internal/apperr"
)

// Persist runs for worker recovery and events for incremental MCP queries.

type dramaQuoteRow struct {
	ID               string `gorm:"primaryKey;type:varchar(64)"`
	OwnerID          string `gorm:"index;type:varchar(36);not null"`
	ClientRunID      string `gorm:"type:varchar(128);not null"`
	RequestJSON      string `gorm:"type:longtext;not null"`
	PlanJSON         string `gorm:"type:longtext;not null"`
	QuoteHash        string `gorm:"type:varchar(80);not null"`
	EstimatedCredits int    `gorm:"not null"`
	// UpperCredits is a legacy NOT NULL column. New quotes mirror the estimate
	// here so an older binary can still read the row after a rollback.
	UpperCredits int       `gorm:"not null"`
	ExpiresAt    time.Time `gorm:"index;not null"`
	UsedAt       *time.Time
	CreatedAt    time.Time
}

func (dramaQuoteRow) TableName() string { return "drama_quotes" }

type dramaRunRow struct {
	ID                 string `gorm:"primaryKey;type:varchar(36)"`
	OwnerID            string `gorm:"index;type:varchar(36);not null"`
	ClientRunID        string `gorm:"uniqueIndex:idx_drama_run_client;type:varchar(128);not null"`
	ContractVersion    string `gorm:"type:varchar(8);not null"`
	Mode               string `gorm:"type:varchar(16);not null"`
	Status             string `gorm:"index;type:varchar(24);not null"`
	Stage              string `gorm:"type:varchar(40);not null"`
	ProjectID          string `gorm:"index;type:varchar(36);not null;default:''"`
	QuoteID            string `gorm:"type:varchar(64);not null;default:''"`
	QuoteHash          string `gorm:"type:varchar(80);not null;default:''"`
	RequestJSON        string `gorm:"type:longtext;not null"`
	PlanJSON           string `gorm:"type:longtext;not null"`
	PlannedEpisodes    int    `gorm:"not null"`
	EpisodeCountSource string `gorm:"type:varchar(16);not null"`
	EstimatedCredits   int    `gorm:"not null"`
	// Legacy column kept for schema and rollback compatibility.
	UpperCredits        int    `gorm:"not null"`
	Progress            int    `gorm:"not null;default:0"`
	CancelRequested     bool   `gorm:"not null;default:false"`
	ApprovalRequired    bool   `gorm:"not null;default:false"`
	FinalQuoteHash      string `gorm:"type:varchar(80);not null;default:''"`
	FinalCredits        int    `gorm:"not null;default:0"`
	ApprovedAt          *time.Time
	ErrorCode           string `gorm:"type:varchar(64);not null;default:''"`
	ErrorMessage        string `gorm:"type:text"`
	GenerationErrorCode string `gorm:"type:varchar(500);not null;default:''"`
	FullSeriesVideo     string `gorm:"type:varchar(255);not null;default:''"`
	CreatedAt           time.Time
	UpdatedAt           time.Time
	StartedAt           *time.Time
	FinishedAt          *time.Time
}

func (dramaRunRow) TableName() string { return "drama_runs" }

type dramaRunEventRow struct {
	RunID        string    `gorm:"primaryKey;type:varchar(36)"`
	Seq          int64     `gorm:"primaryKey;autoIncrement:false"`
	Type         string    `gorm:"type:varchar(64);not null"`
	Stage        string    `gorm:"type:varchar(40);not null;default:''"`
	EpisodeIndex int       `gorm:"not null;default:0"`
	EpisodeCount int       `gorm:"not null;default:0"`
	Progress     int       `gorm:"not null;default:0"`
	Message      string    `gorm:"type:text"`
	DataJSON     string    `gorm:"type:longtext"`
	CreatedAt    time.Time `gorm:"index"`
}

func (dramaRunEventRow) TableName() string { return "drama_run_events" }

type dramaUploadRow struct {
	ID        string    `gorm:"primaryKey;type:varchar(64)"`
	OwnerID   string    `gorm:"index;type:varchar(36);not null"`
	URL       string    `gorm:"type:varchar(255);not null"`
	Mime      string    `gorm:"type:varchar(80);not null"`
	Bytes     int64     `gorm:"not null"`
	ExpiresAt time.Time `gorm:"index;not null"`
	CreatedAt time.Time
}

func (dramaUploadRow) TableName() string { return "drama_uploads" }

func initDramaSchema(db *gorm.DB) error {
	if db == nil {
		return apperr.New("短剧运行数据库未初始化")
	}
	return db.AutoMigrate(&dramaQuoteRow{}, &dramaRunRow{}, &dramaRunEventRow{}, &dramaUploadRow{})
}

func loadDramaUpload(db *gorm.DB, id, ownerID string) (*dramaUploadRow, error) {
	if db == nil || id == "" {
		return nil, apperr.NotFound("参考图上传记录不存在")
	}
	var row dramaUploadRow
	err := db.Where("id = ? AND owner_id = ?", id, ownerID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperr.NotFound("参考图上传记录不存在")
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func saveDramaQuote(db *gorm.DB, q *dramaQuoteRow) error {
	return db.Create(q).Error
}

func loadDramaQuote(db *gorm.DB, id, ownerID string) (*dramaQuoteRow, error) {
	if db == nil || id == "" {
		return nil, apperr.NotFound("报价不存在")
	}
	var row dramaQuoteRow
	err := db.Where("id = ? AND owner_id = ?", id, ownerID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperr.NotFound("报价不存在")
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func markDramaQuoteUsed(db *gorm.DB, id string, at time.Time) error {
	res := db.Model(&dramaQuoteRow{}).Where("id = ? AND used_at IS NULL", id).
		Update("used_at", at)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return dramaConflict("DRAMA_QUOTE_CHANGED", "quoteId", "该报价已使用，请重新报价")
	}
	return nil
}

func createDramaRun(db *gorm.DB, run *dramaRunRow) error {
	return db.Create(run).Error
}

func loadDramaRun(db *gorm.DB, id string) (*dramaRunRow, error) {
	if db == nil || id == "" {
		return nil, apperr.NotFound("短剧任务不存在")
	}
	var row dramaRunRow
	err := db.Where("id = ?", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperr.NotFound("短剧任务不存在")
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func loadDramaRunOwned(db *gorm.DB, id, ownerID string) (*dramaRunRow, error) {
	if db == nil || id == "" {
		return nil, apperr.NotFound("短剧任务不存在")
	}
	var row dramaRunRow
	err := db.Where("id = ? AND owner_id = ?", id, ownerID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperr.NotFound("短剧任务不存在")
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func loadDramaRunByClient(db *gorm.DB, ownerID, clientRunID string) (*dramaRunRow, error) {
	if db == nil || ownerID == "" || clientRunID == "" {
		return nil, nil
	}
	var row dramaRunRow
	err := db.Where("owner_id = ? AND client_run_id = ?", ownerID, clientRunID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func saveDramaRun(db *gorm.DB, run *dramaRunRow) error {
	run.UpdatedAt = time.Now()
	return db.Save(run).Error
}

func updateDramaRunFields(db *gorm.DB, id string, fields map[string]any) error {
	fields["updated_at"] = time.Now()
	return db.Model(&dramaRunRow{}).Where("id = ?", id).Updates(fields).Error
}

func activeDramaRuns(db *gorm.DB) ([]dramaRunRow, error) {
	if db == nil {
		return nil, nil
	}
	var rows []dramaRunRow
	err := db.Where("status IN ?", []string{
		dramaStatusQueued, dramaStatusRunning, dramaStatusApproval,
	}).Order("created_at ASC").Find(&rows).Error
	return rows, err
}

func appendDramaEvent(db *gorm.DB, runID string, ev *DramaRunEventView) error {
	if db == nil || runID == "" || ev == nil {
		return nil
	}
	data, _ := json.Marshal(ev.Data)
	event := dramaRunEventRow{
		RunID: runID, Type: ev.Type, Stage: ev.Stage,
		EpisodeIndex: ev.EpisodeIndex, EpisodeCount: ev.EpisodeCount,
		Progress: ev.Progress, Message: ev.Message, DataJSON: string(data),
		CreatedAt: time.Now(),
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var maxSeq int64
		if err := tx.Model(&dramaRunEventRow{}).Where("run_id = ?", runID).
			Select("COALESCE(MAX(seq),0)").Scan(&maxSeq).Error; err != nil {
			return err
		}
		event.Seq = maxSeq + 1
		ev.Seq = event.Seq
		ev.RunID = runID
		ev.CreatedAt = event.CreatedAt
		return tx.Create(&event).Error
	})
}

func dramaEventsAfter(db *gorm.DB, runID string, after int64, limit int) ([]DramaRunEventView, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	var rows []dramaRunEventRow
	err := db.Where("run_id = ? AND seq > ?", runID, after).
		Order("seq ASC").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]DramaRunEventView, 0, len(rows))
	for _, row := range rows {
		data := map[string]any{}
		if row.DataJSON != "" && row.DataJSON != "null" {
			_ = json.Unmarshal([]byte(row.DataJSON), &data)
		}
		out = append(out, DramaRunEventView{
			Seq: row.Seq, Type: row.Type, RunID: row.RunID,
			Stage: row.Stage, EpisodeIndex: row.EpisodeIndex, EpisodeCount: row.EpisodeCount,
			Progress: row.Progress, Message: row.Message, Data: data,
			CreatedAt: row.CreatedAt,
		})
	}
	return out, nil
}

func latestDramaEventSeq(db *gorm.DB, runID string) (int64, error) {
	var seq int64
	err := db.Model(&dramaRunEventRow{}).Where("run_id = ?", runID).
		Select("COALESCE(MAX(seq),0)").Scan(&seq).Error
	return seq, err
}
