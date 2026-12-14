package repository

import (
	"errors"

	"github.com/SchemaBio/YiJian/server/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CNVBaselineRepository struct {
	db *gorm.DB
}

func NewCNVBaselineRepository() *CNVBaselineRepository { return NewCNVBaselineRepositoryWithDB(nil) }

func NewCNVBaselineRepositoryWithDB(db *gorm.DB) *CNVBaselineRepository {
	return &CNVBaselineRepository{db: db}
}

func (r *CNVBaselineRepository) getDB() *gorm.DB {
	if r != nil && r.db != nil {
		return r.db
	}
	return resolveDB(nil)
}

func (r *CNVBaselineRepository) Create(baseline *model.CNVBaseline, pairs []model.CNVBaselineReadPair) error {
	return r.getDB().Transaction(func(tx *gorm.DB) error {
		var bed model.DataAsset
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&bed, baseline.BEDAssetID).Error; err != nil {
			return err
		}
		if bed.ReadType != model.ReadTypeBed || bed.Status != model.FileStatusCompleted || bed.ValidationStatus != "valid" || bed.ValidationSHA256 == "" {
			return errors.New("BED is unavailable or content validation has not passed")
		}
		if err := tx.Create(baseline).Error; err != nil {
			return err
		}
		for i := range pairs {
			pairs[i].BaselineID = baseline.ID
		}
		if len(pairs) > 0 {
			return tx.Create(&pairs).Error
		}
		return nil
	})
}

func (r *CNVBaselineRepository) List(actor model.OverlayActor) ([]model.CNVBaseline, error) {
	db := r.getDB().Model(&model.CNVBaseline{})
	if actor.SharedInstance {
		db = db.Where("COALESCE(external_org_id, '') = ''")
	} else if actor.Role != string(model.SystemRoleSuperAdmin) {
		if actor.OrgID != "" {
			db = db.Where("external_org_id = ?", actor.OrgID)
		} else {
			db = db.Where("external_org_id = '' AND created_by = ?", actor.UserID)
		}
	}
	var baselines []model.CNVBaseline
	err := db.Order("created_at DESC").Find(&baselines).Error
	return baselines, err
}

func (r *CNVBaselineRepository) FindScopedByUUID(uuid string, actor model.OverlayActor) (*model.CNVBaseline, error) {
	db := r.getDB().Where("uuid = ?", uuid)
	if actor.SharedInstance {
		db = db.Where("COALESCE(external_org_id, '') = ''")
	} else if actor.Role != string(model.SystemRoleSuperAdmin) {
		if actor.OrgID != "" {
			db = db.Where("external_org_id = ?", actor.OrgID)
		} else {
			db = db.Where("external_org_id = '' AND created_by = ?", actor.UserID)
		}
	}
	var baseline model.CNVBaseline
	if err := db.First(&baseline).Error; err != nil {
		return nil, err
	}
	return &baseline, nil
}

func (r *CNVBaselineRepository) FindByID(id uint) (*model.CNVBaseline, error) {
	var baseline model.CNVBaseline
	if err := r.getDB().First(&baseline, id).Error; err != nil {
		return nil, err
	}
	return &baseline, nil
}

func (r *CNVBaselineRepository) FindPairs(baselineID uint) ([]model.CNVBaselineReadPair, error) {
	var pairs []model.CNVBaselineReadPair
	err := r.getDB().Where("baseline_id = ?", baselineID).Order("pair_index").Find(&pairs).Error
	return pairs, err
}
