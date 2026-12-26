package service

import (
	"strings"
	"time"

	"accountbook/internal/licensing"
)

// 离线授权：只为你记账固定用 youraccountbook 这个软件标识，
// 验签公钥与「授权码生成工具」是同一套（编译进 exe），私钥只在授权码生成工具里。
const (
	LicenseSoftwareID   = "youraccountbook"
	LicenseSoftwareName = "只为你记账"
	licenseSettingKey   = "license_code"
)

// LicenseInfo 授权卡片展示的全部信息（未授权时也带机器码，方便用户复制去换授权码）。
// 字段与「只为你管理」授权功能保持一致。
type LicenseInfo struct {
	SoftwareID    string `json:"softwareId"`
	SoftwareName  string `json:"softwareName"`
	Machine       string `json:"machine"`
	HardwareNote  string `json:"hardwareNote"`
	HardwareError string `json:"hardwareError"`
	Fingerprint   string `json:"fingerprint"`

	Authorized bool   `json:"authorized"` // 授权码有效且当前时间未过期
	Expired    bool   `json:"expired"`    // 授权码有效但已过期
	Reason     string `json:"reason"`     // 未授权 / 失败原因；成功时为空
	Warning    string `json:"warning"`    // 验证通过但保存失败之类的提醒

	IssuedAt      int64  `json:"issuedAt"`
	IssuedText    string `json:"issuedText"`
	Expiry        int64  `json:"expiry"`
	ExpiryText    string `json:"expiryText"`
	Permanent     bool   `json:"permanent"`
	RemainSeconds int64  `json:"remainSeconds"`
	RemainText    string `json:"remainText"`

	// 以下兼容字段（卡片暂不使用），与源项目授权信息结构保持一致。
	PopupCount        int   `json:"popupCount"`
	Locked            bool  `json:"locked"`
	UnauthSeconds     int64 `json:"unauthSeconds"`
	LockRemainSeconds int64 `json:"lockRemainSeconds"`
}

func newLicenseInfo() LicenseInfo {
	return LicenseInfo{
		SoftwareID:   LicenseSoftwareID,
		SoftwareName: LicenseSoftwareName,
		Fingerprint:  licensing.Fingerprint(),
	}
}

// licenseMachine 生成当前机器的机器码（主板/BIOS 序列号 + 硬盘序列号 + 软件标识 youraccountbook；
// 序列号读不到时以空字符串占位参与计算，不报错）。
func (s *Service) licenseMachine() (string, licensing.HardwareSerials, error) {
	s.licMu.Lock()
	defer s.licMu.Unlock()
	if !s.licDone {
		s.licSer, s.licErr = licensing.ReadHardwareSerials()
		s.licDone = true
	}
	if s.licErr != nil {
		return "", s.licSer, s.licErr
	}
	return licensing.MachineCode(s.licSer.Mainboard, s.licSer.Disk, LicenseSoftwareID), s.licSer, nil
}

// fillAuthInfo 把一份校验通过的授权信息填进结果。
func fillAuthInfo(info *LicenseInfo, res licensing.VerifyResult, now time.Time) {
	info.Authorized = true
	info.Reason = ""
	info.IssuedAt, info.IssuedText = res.IssuedAt, res.IssuedText
	info.Expiry, info.ExpiryText, info.Permanent = res.Expiry, res.ExpiryText, res.Permanent
	if res.Permanent {
		info.RemainSeconds = 0
		info.RemainText = "永久有效"
		return
	}
	left := res.Expiry - now.Unix()
	if left < 0 {
		left = 0
	}
	info.RemainSeconds = left
	info.RemainText = licensing.FormatRemain(left)
}

// GetLicenseInfo 读取当前授权状态：从设置表取已保存的授权码，用内置公钥按当前时间重新校验。
func (s *Service) GetLicenseInfo() LicenseInfo {
	info := newLicenseInfo()
	info.Reason = "还未授权：把本机机器码发给授权方换取授权码，粘贴后点「验证」"

	machine, hw, herr := s.licenseMachine()
	info.HardwareNote = hw.Note
	if herr != nil {
		info.HardwareError = herr.Error()
		info.Reason = herr.Error()
		return info
	}
	info.Machine = machine

	pub, err := licensing.Key()
	if err != nil {
		info.Reason = "内置公钥读取失败：" + err.Error()
		return info
	}

	code := ""
	if s.DB != nil {
		if raw, ok, err := s.getSettingRaw(s.DB, licenseSettingKey); err == nil && ok {
			code = strings.TrimSpace(raw)
		}
	}
	if code == "" {
		return info
	}

	now := time.Now()
	c := licensing.CheckExpiry(pub, code, LicenseSoftwareID, machine, now)
	if !c.Valid {
		info.Reason = "已保存的授权码无效：" + c.Reason
		return info
	}
	info.IssuedAt, info.IssuedText = c.IssuedAt, c.IssuedText
	info.Expiry, info.ExpiryText, info.Permanent = c.Expiry, c.ExpiryText, c.Permanent
	if c.Expired {
		info.Expired = true
		info.RemainSeconds = 0
		info.RemainText = "已过期 " + licensing.FormatRemain(-c.Remaining)
		info.Reason = "授权已过期：有效期到 " + c.ExpiryText + "，请重新授权"
		return info
	}
	info.Authorized = true
	info.Reason = ""
	if c.Permanent {
		info.RemainText = "永久有效"
	} else {
		info.RemainSeconds = c.Remaining
		info.RemainText = licensing.FormatRemain(c.Remaining)
	}
	return info
}

// VerifyLicense 「验证」按钮：用内置公钥校验用户粘贴的授权码。
// 通过（签名正确、软件标识是 youraccountbook、机器码是本机、未过期）后保存授权码，下次启动自动认。
func (s *Service) VerifyLicense(code string) LicenseInfo {
	info := newLicenseInfo()
	code = strings.TrimSpace(code)
	if code == "" {
		info.Reason = "先把授权码粘贴进来"
		return info
	}

	machine, hw, herr := s.licenseMachine()
	info.HardwareNote = hw.Note
	if herr != nil {
		info.HardwareError = herr.Error()
		info.Reason = herr.Error()
		return info
	}
	info.Machine = machine

	pub, err := licensing.Key()
	if err != nil {
		info.Reason = "内置公钥读取失败：" + err.Error()
		return info
	}

	now := time.Now()
	res := licensing.Verify(pub, code, LicenseSoftwareID, machine, now)
	if !res.OK {
		info.Reason = res.Reason
		return info
	}
	fillAuthInfo(&info, res, now)

	// 保存规范化后的授权码（去掉首尾空白）
	if s.DB != nil {
		if err := upsertSetting(s.DB, licenseSettingKey, code); err != nil {
			info.Warning = "验证通过，但授权码没能保存下来（下次启动要重新输入）：" + err.Error()
		}
	} else {
		info.Warning = "验证通过，但数据库不可用，授权码没能保存（重启后要重新输入）"
	}
	return info
}
