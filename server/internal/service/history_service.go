package service

import (
	"gorm.io/gorm"
	"context"

	"github.com/SchemaBio/YiJian/server/internal/config"
	"github.com/SchemaBio/YiJian/server/internal/model"
	"github.com/SchemaBio/YiJian/server/internal/repository"
)

// HistoryService handles history business logic
type HistoryService struct {
	db *gorm.DB
	cfg  *config.Config
	repo *repository.HistoryRepository
}

// NewHistoryService creates a new history service
func NewHistoryService(cfg *config.Config) *HistoryService {
	return &HistoryService{
		cfg:  cfg,
		repo: repository.NewHistoryRepository(),
	}
}

func (s *HistoryService) GetGroupedSNVIndels(ctx context.Context, query *model.HistoryListQuery) ([]model.GroupedSNVIndel, int64, error) {
	return s.repo.GetGroupedSNVIndelsFromEvents(query)
}

func (s *HistoryService) GetGroupedCNVSegments(ctx context.Context, query *model.HistoryListQuery) ([]model.GroupedCNVSegment, int64, error) {
	return s.repo.GetGroupedCNVSegmentsFromEvents(query)
}

func (s *HistoryService) GetGroupedCNVExons(ctx context.Context, query *model.HistoryListQuery) ([]model.GroupedCNVExon, int64, error) {
	return s.repo.GetGroupedCNVExonsFromEvents(query)
}

func (s *HistoryService) GetGroupedSTRs(ctx context.Context, query *model.HistoryListQuery) ([]model.GroupedSTR, int64, error) {
	return s.repo.GetGroupedSTRsFromEvents(query)
}

func (s *HistoryService) GetGroupedMEIs(ctx context.Context, query *model.HistoryListQuery) ([]model.GroupedMEI, int64, error) {
	return s.repo.GetGroupedMEIsFromEvents(query)
}

func (s *HistoryService) GetGroupedMTVariants(ctx context.Context, query *model.HistoryListQuery) ([]model.GroupedMTVariant, int64, error) {
	return s.repo.GetGroupedMTVariantsFromEvents(query)
}

func (s *HistoryService) GetGroupedUPDRegions(ctx context.Context, query *model.HistoryListQuery) ([]model.GroupedUPDRegion, int64, error) {
	return s.repo.GetGroupedUPDRegionsFromEvents(query)
}

func (s *HistoryService) WithDB(db *gorm.DB) *HistoryService {
	s.db = db
	return s
}

func (s *HistoryService) getDB() *gorm.DB {
	if s != nil && s.db != nil {
		return s.db
	}
	return resolveDB(nil)
}
