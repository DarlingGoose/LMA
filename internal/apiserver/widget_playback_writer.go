package apiserver

import (
	"context"
	"net/http"
	"time"
)

func preparePlaybackWriter(
	w http.ResponseWriter,
	ctx context.Context,
) (func(), error) {
	controller := http.NewResponseController(w)

	if deadline, ok := ctx.Deadline(); ok {
		if err := controller.SetWriteDeadline(deadline); err != nil {
			return nil, err
		}
	}

	stopWatcher := make(chan struct{})
	watcherDone := make(chan struct{})

	go func() {
		defer close(watcherDone)

		select {
		case <-ctx.Done():
			_ = controller.SetWriteDeadline(time.Now())
		case <-stopWatcher:
		}
	}()

	return func() {
		close(stopWatcher)
		<-watcherDone
		_ = controller.SetWriteDeadline(time.Time{})
	}, nil
}
