package sqlite

import "fmt"

// SystemMetricRecord is one host resource sample persisted by the metrics collector.
type SystemMetricRecord struct {
	SampledAt   int64
	CPU         float64
	Memory      float64
	MemoryUsed  uint64
	MemoryTotal uint64
	Disk        float64
	DiskUsed    uint64
	DiskTotal   uint64
}

// ISystemMetricsRepository is the replaceable persistence interface for host metrics history.
type ISystemMetricsRepository interface {
	InsertSystemMetric(record SystemMetricRecord) error
	ListSystemMetrics(sinceUnix int64, limit int) ([]SystemMetricRecord, error)
	PruneSystemMetricsBefore(cutoffUnix int64) (int64, error)
}

func (r *Store) initSystemMetrics() error {
	_, err := r.db.Exec(`
		CREATE TABLE IF NOT EXISTS system_metrics (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			sampled_at INTEGER NOT NULL,
			cpu REAL NOT NULL,
			memory REAL NOT NULL,
			memory_used INTEGER NOT NULL,
			memory_total INTEGER NOT NULL,
			disk REAL NOT NULL,
			disk_used INTEGER NOT NULL,
			disk_total INTEGER NOT NULL
		)`)
	if err != nil {
		return fmt.Errorf("创建系统指标表失败: %w", err)
	}
	_, err = r.db.Exec(`CREATE INDEX IF NOT EXISTS idx_system_metrics_sampled_at ON system_metrics(sampled_at)`)
	if err != nil {
		return fmt.Errorf("创建系统指标索引失败: %w", err)
	}
	return nil
}

// InsertSystemMetric appends one host resource sample.
func (r *Store) InsertSystemMetric(record SystemMetricRecord) error {
	_, err := r.db.Exec(
		`INSERT INTO system_metrics
			(sampled_at, cpu, memory, memory_used, memory_total, disk, disk_used, disk_total)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		record.SampledAt,
		record.CPU,
		record.Memory,
		int64(record.MemoryUsed),
		int64(record.MemoryTotal),
		record.Disk,
		int64(record.DiskUsed),
		int64(record.DiskTotal),
	)
	if err != nil {
		return fmt.Errorf("写入系统指标失败: %w", err)
	}
	return nil
}

// ListSystemMetrics returns samples at or after sinceUnix in ascending chronological order.
func (r *Store) ListSystemMetrics(sinceUnix int64, limit int) ([]SystemMetricRecord, error) {
	query := `SELECT sampled_at, cpu, memory, memory_used, memory_total, disk, disk_used, disk_total
		FROM system_metrics WHERE sampled_at >= ? ORDER BY sampled_at ASC`
	args := make([]any, 0, 2)
	args = append(args, sinceUnix)
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询系统指标失败: %w", err)
	}
	defer rows.Close()

	records := make([]SystemMetricRecord, 0)
	for rows.Next() {
		var (
			rec                     SystemMetricRecord
			memoryUsed, memoryTotal int64
			diskUsed, diskTotal     int64
		)
		if err := rows.Scan(
			&rec.SampledAt,
			&rec.CPU,
			&rec.Memory,
			&memoryUsed,
			&memoryTotal,
			&rec.Disk,
			&diskUsed,
			&diskTotal,
		); err != nil {
			return nil, fmt.Errorf("解析系统指标失败: %w", err)
		}
		rec.MemoryUsed = uint64(memoryUsed)
		rec.MemoryTotal = uint64(memoryTotal)
		rec.DiskUsed = uint64(diskUsed)
		rec.DiskTotal = uint64(diskTotal)
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return records, nil
}

// PruneSystemMetricsBefore deletes samples strictly older than cutoffUnix.
func (r *Store) PruneSystemMetricsBefore(cutoffUnix int64) (int64, error) {
	result, err := r.db.Exec(`DELETE FROM system_metrics WHERE sampled_at < ?`, cutoffUnix)
	if err != nil {
		return 0, fmt.Errorf("清理系统指标失败: %w", err)
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("统计清理系统指标失败: %w", err)
	}
	return deleted, nil
}
