package tui

// runCleanWorker cleans targets one at a time on a worker goroutine. Once the
// context is cancelled it starts nothing new and does not rescan; the final
// CleanAllDoneMsg reports whether it was cancelled and how many were skipped.
func runCleanWorker(env workerEnv, targets []cleanTarget, program Sender) {
	total := len(targets)
	var totalFreed int64
	failed, done := 0, 0
	defer func() {
		program.Send(CleanAllDoneMsg{
			Generation: env.generation,
			BytesFreed: totalFreed,
			Failed:     failed,
			Cancelled:  env.ctx.Err() != nil,
			Skipped:    total - done,
		})
	}()
	for i, target := range targets {
		if env.ctx.Err() != nil {
			return
		}
		freed, fail := cleanOneItem(env, target.item, target.source, i, total, program)
		totalFreed += freed
		failed += fail
		done++
		if env.ctx.Err() != nil {
			return
		}
		rescanCategory(env.ctx, env.platform, program, env.generation, target.item.Category, true)
	}
}
