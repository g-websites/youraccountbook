package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"accountbook/internal/config"
	"accountbook/internal/licensing"
)

func newLicenseTestService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	p := config.Paths{
		DataDir:    dir,
		ConfigDir:  filepath.Join(dir, "config"),
		LogsDir:    filepath.Join(dir, "logs"),
		DataSubdir: filepath.Join(dir, "data"),
	}
	p.DBPath = filepath.Join(p.DataSubdir, "account.db")
	p.ConfigPath = filepath.Join(p.ConfigDir, "app_config.json")
	p.LogPath = filepath.Join(p.LogsDir, "app.log")
	svc, err := New(p, config.NewLogger(p.LogPath))
	if err != nil {
		t.Fatalf("service.New: %v", err)
	}
	t.Cleanup(svc.Close)
	return svc
}

// TestLicenseVerifyWithGeneratorKey 用「授权码生成工具」同一把私钥签发 youraccountbook 授权码，
// 验证本软件能校验通过、能保存并在重启（重新读取）后仍有效。
func TestLicenseVerifyWithGeneratorKey(t *testing.T) {
	privPEM, err := os.ReadFile(filepath.Join("..", "..", "..", "filesystem", "auth", "keys", "privkey", "private.pem"))
	if err != nil {
		t.Skipf("未找到源项目私钥，跳过：%v", err)
	}
	priv, err := licensing.ParsePrivateKeyPEM(privPEM)
	if err != nil {
		t.Fatalf("解析测试私钥失败：%v", err)
	}
	svc := newLicenseTestService(t)
	machine, _, err := svc.licenseMachine()
	if err != nil {
		t.Skipf("本机读不到硬件序列号，跳过：%v", err)
	}
	if err := licensing.ValidateMachine(machine); err != nil {
		t.Fatalf("机器码格式不对：%q（%v）", machine, err)
	}
	if again, _, err := svc.licenseMachine(); err != nil || again != machine {
		t.Fatalf("机器码不稳定：%q vs %q", again, machine)
	}

	before := svc.GetLicenseInfo()
	if before.Authorized || before.Machine != machine || before.SoftwareID != "youraccountbook" || before.SoftwareName != "只为你记账" {
		t.Fatalf("未授权状态不对：%+v", before)
	}

	now := time.Now()
	issued := now.Unix() - 60
	expiry := now.Unix() + 30*24*3600
	code, err := licensing.MakeLicense(priv, LicenseSoftwareID, issued, expiry, machine)
	if err != nil {
		t.Fatalf("生成授权码失败：%v", err)
	}

	res := svc.VerifyLicense("  " + code + "\n")
	if !res.Authorized || res.Reason != "" {
		t.Fatalf("有效授权码验证没通过：%+v", res)
	}
	if res.SoftwareID != "youraccountbook" || res.SoftwareName != "只为你记账" || res.Machine != machine {
		t.Fatalf("授权信息字段不对：%+v", res)
	}
	if res.IssuedAt != issued || res.Expiry != expiry || res.Permanent || !strings.Contains(res.RemainText, "天") {
		t.Fatalf("时间信息不对：%+v", res)
	}

	got := svc.GetLicenseInfo()
	if !got.Authorized || got.Machine != machine || got.Expiry != expiry {
		t.Fatalf("验证后未保存 / 读回不对：%+v", got)
	}

	// 别的软件标识的授权码不能用
	other, err := licensing.MakeLicense(priv, "yourfilesystem", issued, expiry, machine)
	if err != nil {
		t.Fatalf("生成其他软件授权码失败：%v", err)
	}
	if r := svc.VerifyLicense(other); r.Authorized {
		t.Fatalf("别的软件标识的授权码不应通过：%+v", r)
	}

	// 永久授权
	perm, err := licensing.MakeLicense(priv, LicenseSoftwareID, now.Unix(), licensing.PermanentExpiry, machine)
	if err != nil {
		t.Fatalf("生成永久授权失败：%v", err)
	}
	pr := svc.VerifyLicense(perm)
	if !pr.Authorized || !pr.Permanent || pr.RemainText != "永久有效" {
		t.Fatalf("永久授权不正确：%+v", pr)
	}

	// 篡改授权码
	tampered := code[:len(code)-2] + "AA"
	if r := svc.VerifyLicense(tampered); r.Authorized {
		t.Fatalf("篡改后的授权码不应通过：%+v", r)
	}
}
