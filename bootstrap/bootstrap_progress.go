package bootstrap

// Progress receives one bounded preparation stage. done counts finished units:
// it is zero when the stage starts and total when the stage ends.
type Progress func(stage string, done, total int)

func (p Progress) started(stage string, total int) {
	if p != nil {
		p(stage, 0, total)
	}
}

func (p Progress) progressed(stage string, done, total int) {
	if p != nil {
		p(stage, done, total)
	}
}

func (p Progress) finished(stage string, total int) {
	if p != nil {
		p(stage, total, total)
	}
}
