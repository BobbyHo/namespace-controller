package log

import (
	"github.com/go-logr/logr"
	"github.com/go-logr/zapr"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// Warn emits a WARN-level log entry when the logr sink is backed by zap.
// logr has no native Warn level (only Info and Error), so we reach through the
// zapr.Underlier interface to call zap's Warn directly. Falls back to Info when
// the underlying logger is not zap (e.g. in tests using a logr test sink).
func Warn(l logr.Logger, msg string, keysAndValues ...any) {
	sink := l.GetSink()
	if sink == nil {
		return
	}
	if u, ok := sink.(zapr.Underlier); ok {
		fields := make([]zap.Field, 0, len(keysAndValues)/2)
		for i := 0; i+1 < len(keysAndValues); i += 2 {
			key, _ := keysAndValues[i].(string)
			fields = append(fields, zap.Field{
				Key:       key,
				Type:      zapcore.ReflectType,
				Interface: keysAndValues[i+1],
			})
		}
		u.GetUnderlying().Warn(msg, fields...)
		return
	}
	l.Info(msg, keysAndValues...)
}
