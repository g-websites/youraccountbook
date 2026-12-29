package service

import (
	"fmt"
	"strings"
	"time"

	"accountbook/internal/models"
)

func validateTransferIn(in models.TransferIn) error {
	if err := validateStrLen("source_asset", in.SourceAsset, 1, 50); err != nil {
		return err
	}
	if err := validateStrLen("target_asset", in.TargetAsset, 1, 50); err != nil {
		return err
	}
	if !(in.Amount > 0) {
		return httpErr(422, "amount: 必须大于 0")
	}
	if in.Fee < 0 {
		return httpErr(422, "fee: 不能为负数")
	}
	if err := validateStrLen("fee_category", in.FeeCategory, 0, 30); err != nil {
		return err
	}
	if err := validateStrLen("note", in.Note, 0, 300); err != nil {
		return err
	}
	if in.Date == "" {
		return httpErr(422, "date: 字段必填")
	}
	return nil
}

// applyTransferRepayment 对应 1.0 _apply_transfer_repayment：
// 本金只更新两边资产流水，不进明细账本；手续费 >0 时按支出单独记一笔。
func applyTransferRepayment(q querier, in models.TransferIn, kind, transferUUID, feeTxUUID string) (bool, error) {
	source, target := in.SourceAsset, in.TargetAsset
	if source == target {
		if kind == "transfer" {
			return false, httpErr(400, "转出资产和转入资产不能相同")
		}
		return false, httpErr(400, "还款来源资产和负债资产不能相同")
	}
	if _, err := time.ParseInLocation("2006-01-02", in.Date, time.Local); err != nil {
		if _, err2 := time.ParseInLocation("2006-1-2", in.Date, time.Local); err2 != nil {
			return false, httpErr(400, "日期格式错误，应为YYYY-MM-DD")
		}
	}
	amount := round2(in.Amount)
	fee := round2(in.Fee)
	if amount <= 0 {
		return false, httpErr(400, "金额必须大于 0")
	}
	if fee < 0 {
		return false, httpErr(400, "手续费不能为负数")
	}

	var refType, reasonOut, reasonIn, feeReason, feeNotePrefix string
	if kind == "transfer" {
		refType = "transfer"
		reasonOut = fmt.Sprintf("资产转账转出：从%s转给%s", source, target)
		reasonIn = fmt.Sprintf("资产转账转入：收到%s转账", source)
		feeReason = fmt.Sprintf("资产转账手续费：从%s转给%s", source, target)
		feeNotePrefix = "资产转账手续费"
	} else {
		refType = "repayment"
		reasonOut = fmt.Sprintf("还款支出：用%s为%s还款", source, target)
		reasonIn = fmt.Sprintf("还款到账：%s为%s还款", source, target)
		feeReason = fmt.Sprintf("还款手续费：用%s为%s还款", source, target)
		feeNotePrefix = "还款手续费"
	}

	if err := adjustAssetAmount(q, source, -amount, reasonOut, refType); err != nil {
		return false, err
	}
	if err := adjustAssetAmount(q, target, amount, reasonIn, refType); err != nil {
		return false, err
	}

	feeRecorded := false
	if fee > 0 {
		category := in.FeeCategory
		if category == "" {
			category = "其他"
		}
		note := feeNotePrefix
		if in.Note != "" {
			note = feeNotePrefix + "；" + in.Note
		}
		now := models.NowDB()
		res, err := q.Exec(`INSERT INTO transactions (kind, category, channel, amount, note, date, time, created_at, sync_uuid, sync_derived)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`,
			"expense", category, source, fee, note, in.Date, models.NowTimeDB(), now, feeTxUUID)
		if err != nil {
			return false, err
		}
		feeID, err := res.LastInsertId()
		if err != nil {
			return false, err
		}
		if err := adjustAssetBalance(q, source, "expense", fee, false, feeReason, refType+"_fee", &feeID, ""); err != nil {
			return false, err
		}
		feeRecorded = true
	}
	return feeRecorded, nil
}

func (s *Service) runTransferRepayment(in models.TransferIn, kind string) (map[string]any, error) {
	if err := validateTransferIn(in); err != nil {
		return nil, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	transferUUID := newUUID()
	feeTxUUID := ""
	if round2(in.Fee) > 0 {
		feeTxUUID = transferUUID + "-fee"
	}
	feeRecorded, err := applyTransferRepayment(tx, in, kind, transferUUID, feeTxUUID)
	if err != nil {
		return nil, err
	}
	if err := recordTransferLocal(tx, transferUUID, kind, in, feeRecorded, feeTxUUID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "fee_recorded": feeRecorded}, nil
}

// CreateTransfer 对应 POST /api/transfer 与 POST /api/ai/transfer。
func (s *Service) CreateTransfer(in models.TransferIn) (map[string]any, error) {
	return s.runTransferRepayment(in, "transfer")
}

// CreateRepayment 对应 POST /api/ai/repayment。
func (s *Service) CreateRepayment(in models.TransferIn) (map[string]any, error) {
	return s.runTransferRepayment(in, "repayment")
}

var _ = strings.TrimSpace
