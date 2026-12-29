package tui

import "github.com/lgldsilva/updash/internal/model"

// runCleanWorker cleans targets one at a time on a worker goroutine. Once the
// context is cancelled it starts nothing new and does not rescan; the final
// CleanAllDoneMsg reports whether it was cancelled and how many were skipped.
func runCleanWorker(env workerEnv, targets []cleanTarget, program Sender) {
	total := len(targets)
	msg := CleanAllDoneMsg{Generation: env.generation, Skipped: total}
	defer func() {
		msg.Cancelled = env.ctx.Err() != nil
		program.Send(msg)
	}()
	for i, target := range targets {
		if env.ctx.Err() != nil {
			return
		}
		freed, fail, removed := cleanOneItem(env, target.item, target.source, i, total, program)
		msg.BytesFreed += freed
		msg.RemovedContainers += removed
		msg.Failed += fail
		msg.Skipped--
		if target.item.Category == model.CatDockerClean && fail == 0 {
			msg.DockerCompleted = true
		}
		if env.ctx.Err() != nil {
			return
		}
		rescanCategory(env.ctx, env.platform, program, env.generation, target.item.Category, true)
	}
}
