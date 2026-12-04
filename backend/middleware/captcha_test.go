package middleware

import (
	"strings"
	"testing"
)

// captchaCharset 与 Generate 中的字符集保持一致的唯一事实来源测试。
// 字符集里的每个字符都必须有独立的字形定义——否则渲染时落入 default 椭圆，
// 用户看到的验证码与真实答案对不上（历史上 g/h/i/k 就是如此）。
func TestCaptchaCharsetAllHaveDistinctGlyphs(t *testing.T) {
	charSet := "ABCDEFGHJKLMNPQRTUVWXYabcdefjmnpqrstuvwxy23456789"

	defaultPattern := getCharPattern('§') // 未定义字符命中 default 分支
	for _, ch := range charSet {
		if getCharPattern(ch) == defaultPattern {
			t.Errorf("charset char %q has no glyph definition (falls into default oval)", ch)
		}
	}
}

// 生成大量验证码，确保只包含字符集内的字符（没有未定义字形混入）。
func TestGeneratedCaptchaOnlyUsesCharset(t *testing.T) {
	charSet := "ABCDEFGHJKLMNPQRTUVWXYabcdefjmnpqrstuvwxy23456789"
	mgr := GetCaptchaManager()

	for i := 0; i < 50; i++ {
		id, _, err := mgr.Generate()
		if err != nil {
			t.Fatal(err)
		}
		mgr.RLock()
		code := mgr.codes[id].Code
		mgr.RUnlock()
		for _, ch := range code {
			if !strings.ContainsRune(charSet, ch) {
				t.Fatalf("generated code %q contains out-of-charset char %q", code, ch)
			}
		}
	}
}

// 形状雷同组合不得共存于字符集（5x7 像素下无法区分）。
func TestCaptchaCharsetExcludesAmbiguousPairs(t *testing.T) {
	charSet := "ABCDEFGHJKLMNPQRTUVWXYabcdefjmnpqrstuvwxy23456789"
	ambiguous := []struct{ a, b, reason string }{
		{"Z", "2", "Z 与 2 像素形状相同"},
		{"S", "5", "S 与 5 像素形状相同"},
		{"O", "0", "O 与 0 无法区分"},
		{"o", "0", "o 与 0 无法区分"},
	}
	for _, pair := range ambiguous {
		a := strings.Contains(charSet, pair.a)
		b := strings.Contains(charSet, pair.b)
		if a && b {
			t.Errorf("%s: both %q and %q in charset", pair.reason, pair.a, pair.b)
		}
	}
	// 数字 0/1 一律不该出现（没有字形定义，且是混淆源头）
	for _, digit := range []string{"0", "1"} {
		if strings.Contains(charSet, digit) {
			t.Errorf("digit %q must not be in charset", digit)
		}
	}
}

// 验证逻辑：大小写不敏感、一次性消耗。
func TestCaptchaVerifySemantics(t *testing.T) {
	mgr := GetCaptchaManager()
	mgr.SeedForTest("semantics-test", "ab23")

	if !mgr.Verify("semantics-test", "AB23") {
		t.Fatal("verify must be case-insensitive")
	}
	// 一次性：同一个 id 第二次验证必失败
	mgr.SeedForTest("semantics-test2", "ab23")
	mgr.Verify("semantics-test2", "ab23")
	if mgr.Verify("semantics-test2", "ab23") {
		t.Fatal("captcha must be single-use")
	}
	// 错误答案也消耗（暴力枚举无效）
	mgr.SeedForTest("semantics-test3", "ab23")
	mgr.Verify("semantics-test3", "xxxx")
	if mgr.Verify("semantics-test3", "ab23") {
		t.Fatal("wrong attempt must also consume the captcha")
	}
}
