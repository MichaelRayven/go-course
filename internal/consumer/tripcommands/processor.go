package tripcommands

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
)

type Result string

const (
	ResultOK        Result = "ok"
	ResultDuplicate Result = "duplicate"
	ResultDLQ       Result = "dlq"
)

var errConcurrentDuplicate = errors.New("command already processed concurrently")

// Processor executes CreateTripCommand idempotently by recording command_id
// in processed_commands within the same database transaction as trip creation.
type Processor struct {
	creator tripCreator
	inbox   commandInbox
	tx      txManager
	now     func() time.Time
}

func NewProcessor(creator tripCreator, inbox commandInbox, tx txManager, now func() time.Time) *Processor {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Processor{
		creator: creator,
		inbox:   inbox,
		tx:      tx,
		now:     now,
	}
}

func (p *Processor) Process(ctx context.Context, cmd parsedCommand) (Result, error) {
	result := ResultOK

	err := p.tx.Do(ctx, func(txCtx context.Context) error {
		exists, txErr := p.inbox.Exists(txCtx, cmd.CommandID)
		if txErr != nil {
			return fmt.Errorf("check command inbox: %w", txErr)
		}
		if exists {
			result = ResultDuplicate
			return nil
		}

		created, txErr := p.creator.Execute(txCtx, cmd.Input)
		if txErr != nil {
			return fmt.Errorf("create trip from command: %w", txErr)
		}

		inserted, txErr := p.inbox.MarkProcessed(txCtx, cmd.CommandID, created.ID, p.now())
		if txErr != nil {
			return fmt.Errorf("mark command processed: %w", txErr)
		}
		if !inserted {
			return errConcurrentDuplicate
		}

		return nil
	})
	if err != nil {
		if errors.Is(err, errConcurrentDuplicate) {
			return ResultDuplicate, nil
		}

		// Handle concurrent redelivery race: if another consumer processed
		// the exact same command_id while we were inserting into trips,
		// the unique active-driver index raises ErrDriverBusy.
		if errors.Is(err, trip.ErrDriverBusy) {
			exists, checkErr := p.inbox.Exists(ctx, cmd.CommandID)
			if checkErr == nil && exists {
				return ResultDuplicate, nil
			}
		}

		return "", err
	}

	return result, nil
}
