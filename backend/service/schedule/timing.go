package schedule

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata" // Minimal Docker images may not have a zoneinfo database.

	"github.com/robfig/cron/v3"

	model "rabbit-panel/model/schedule"
)

var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
var numericCron = regexp.MustCompile(`^[0-9*/ ,-]+$`)

func NextAt(rule model.Timing, now time.Time) (int64, error) {
	if rule.Timezone == "" || rule.Timezone == "Local" || len(rule.Timezone) > 80 {
		return 0, fmt.Errorf("%w: 请选择时区", model.ErrInvalid)
	}
	zone, err := time.LoadLocation(rule.Timezone)
	if err != nil {
		return 0, fmt.Errorf("%w: 未知时区", model.ErrInvalid)
	}
	if !isNumericCron(rule.Cron) {
		return 0, fmt.Errorf("%w: 请使用五段数字 Cron 表达式", model.ErrInvalid)
	}
	schedule, err := cronParser.Parse(rule.Cron)
	if err != nil {
		return 0, fmt.Errorf("%w: Cron: %v", model.ErrInvalid, err)
	}
	next := schedule.Next(now.In(zone))
	if next.IsZero() {
		return 0, fmt.Errorf("%w: 找不到可执行的日期", model.ErrInvalid)
	}
	return next.Unix(), nil
}

func isNumericCron(value string) bool {
	if len(value) > 120 || !numericCron.MatchString(value) {
		return false
	}
	fields := strings.Fields(value)
	if len(fields) != 5 {
		return false
	}
	for _, field := range fields {
		if strings.HasPrefix(field, ",") || strings.HasSuffix(field, ",") || strings.Contains(field, ",,") {
			return false
		}
	}
	return true
}
