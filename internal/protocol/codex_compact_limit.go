package protocol

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ErrBadCodexAutoCompactLimit 表示自动压缩阈值格式无效或超出允许范围。
var ErrBadCodexAutoCompactLimit = errors.New("自动压缩阈值格式有误或超出范围")

// ValidateCodexAutoCompactTokenLimit 校验已解析的自动压缩阈值整数：0 表示留空沿用本机默认，
// 非 0 时须落在 [MinCodexAutoCompactTokenLimit, MaxCodexAutoCompactTokenLimit] 范围内。
func ValidateCodexAutoCompactTokenLimit(v int) error {
	if v == 0 {
		return nil
	}
	if v < MinCodexAutoCompactTokenLimit || v > MaxCodexAutoCompactTokenLimit {
		return fmt.Errorf("%w：需在 %d～%d 之间（如 250k 或 250000）", ErrBadCodexAutoCompactLimit, MinCodexAutoCompactTokenLimit, MaxCodexAutoCompactTokenLimit)
	}
	return nil
}

// ParseCodexAutoCompactTokenLimit 解析用户输入的自动压缩阈值（如 "250k"、"250K"、"250000"、"250,000"、"0.25m"）。
// 留空返回 (0, nil) 表示清除并沿用本机默认值；非法字符、小数无法整除或超范围一律报错，绝不静默截断。
func ParseCodexAutoCompactTokenLimit(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, nil
	}
	// 允许千分位逗号和下划线，以及数字和单位之间的单个或多个空格（如 "250 k"）
	s = strings.ReplaceAll(s, ",", "")
	s = strings.ReplaceAll(s, "_", "")
	s = strings.TrimSpace(s)

	mult := int64(1)
	last := s[len(s)-1]
	switch last {
	case 'k', 'K':
		mult = 1000
		s = strings.TrimSpace(s[:len(s)-1])
	case 'm', 'M':
		mult = 1_000_000
		s = strings.TrimSpace(s[:len(s)-1])
	}
	if s == "" {
		return 0, fmt.Errorf("%w：请填写数字或带 k / m 后缀的值（如 250k、250000）", ErrBadCodexAutoCompactLimit)
	}
	if strings.HasPrefix(s, "+") || strings.HasPrefix(s, "-") {
		return 0, fmt.Errorf("%w：请填写正整数（如 250k 或 250000）", ErrBadCodexAutoCompactLimit)
	}

	var total int64
	if strings.ContainsRune(s, '.') {
		if mult == 1 {
			return 0, fmt.Errorf("%w：不带单位时请填写整数（如 250000）", ErrBadCodexAutoCompactLimit)
		}
		intPart, fracPart, ok := strings.Cut(s, ".")
		if !ok || intPart == "" || fracPart == "" || strings.ContainsRune(fracPart, '.') {
			return 0, fmt.Errorf("%w：请填写有效数值（如 250k、250000）", ErrBadCodexAutoCompactLimit)
		}
		if !allDigits(intPart) || !allDigits(fracPart) {
			return 0, fmt.Errorf("%w：请填写有效数值（如 250k、250000）", ErrBadCodexAutoCompactLimit)
		}
		// 去掉小数尾部的零再判断能否整除 mult，确保不会静默截断精度
		fracTrim := strings.TrimRight(fracPart, "0")
		scale := int64(1)
		for range len(fracTrim) {
			if scale > mult {
				return 0, fmt.Errorf("%w：换算为 token 数必须是整数", ErrBadCodexAutoCompactLimit)
			}
			scale *= 10
		}
		if mult%scale != 0 {
			return 0, fmt.Errorf("%w：换算为 token 数必须是整数", ErrBadCodexAutoCompactLimit)
		}
		iv, err := strconv.ParseInt(intPart, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%w：数值过大", ErrBadCodexAutoCompactLimit)
		}
		var fv int64
		if fracTrim != "" {
			fv, err = strconv.ParseInt(fracTrim, 10, 64)
			if err != nil {
				return 0, fmt.Errorf("%w：数值过大", ErrBadCodexAutoCompactLimit)
			}
		}
		if iv > math.MaxInt64/mult {
			return 0, fmt.Errorf("%w：数值过大", ErrBadCodexAutoCompactLimit)
		}
		total = iv*mult + fv*(mult/scale)
	} else {
		if !allDigits(s) {
			return 0, fmt.Errorf("%w：请填写数字或带 k / m 后缀的值（如 250k、250000）", ErrBadCodexAutoCompactLimit)
		}
		iv, err := strconv.ParseInt(s, 10, 64)
		if err != nil || iv > math.MaxInt64/mult {
			return 0, fmt.Errorf("%w：数值过大", ErrBadCodexAutoCompactLimit)
		}
		total = iv * mult
	}
	if total <= 0 || total < MinCodexAutoCompactTokenLimit || total > MaxCodexAutoCompactTokenLimit {
		return 0, fmt.Errorf("%w：需在 %d～%d 之间（如 250k 或 250000）", ErrBadCodexAutoCompactLimit, MinCodexAutoCompactTokenLimit, MaxCodexAutoCompactTokenLimit)
	}
	return int(total), nil
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
