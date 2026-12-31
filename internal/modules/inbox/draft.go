package inbox

import (
	"context"
	"errors"

	"go.laravel.com/notification"

	"github.com/gratiflow/flint-go/internal/panelweb"
)

// Text is the complete title and optional body for one recipient.
type Text struct {
	Title   string
	Message string
}

// Draft exists only during a call. Only the resulting Message reaches Laravel.
type Draft struct {
	Message   Message
	BuildText func(context.Context) (Text, error)
}

// Validate checks the original event key before a broadcast derives per-user
// keys. Ignore both supplied text fields if the builder will replace them.
func (d Draft) Validate() error {
	return d.Message.validate(d.BuildText == nil)
}

// Application and locale errors can wrap a policy denial. A broadcast must
// report them while skipping only denials from Flint's admission checks.
type preparationError struct{ cause error }

func (e preparationError) Error() string { return "flint: could not prepare inbox text" }
func (e preparationError) Unwrap() error { return e.cause }

func IsPreparationError(err error) bool {
	_, ok := errors.AsType[preparationError](err)
	return ok
}

func (d Draft) build(ctx context.Context) (Message, error) {
	if err := ctx.Err(); err != nil {
		return Message{}, err
	}
	text, err := d.BuildText(ctx)
	if err != nil {
		return Message{}, errors.Join(err, ctx.Err())
	}
	if err := ctx.Err(); err != nil {
		return Message{}, err
	}
	d.Message.Title, d.Message.Message = text.Title, text.Message
	return d.Message, d.Message.Validate()
}

// Send resolves a recipient before preparing any personalized text. Plain
// messages retain the usual Laravel validation and delivery context.
func (s *Service) Send(ctx context.Context, draft Draft, queued bool) error {
	if draft.BuildText != nil {
		if err := draft.Validate(); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	to, recipient, err := s.authorizedRecipient(ctx)
	if err != nil {
		return err
	}
	// Current identifies the destination, but the caller's context can
	// still carry a different tenant, especially during a broadcast.
	if draft.BuildText != nil && s.scope != nil {
		to, err = s.deliveryContext(to, recipient)
		if err != nil {
			return err
		}
	}
	msg := draft.Message
	if draft.BuildText != nil {
		language, err := s.host.Locale(to, recipient.Principal)
		if err != nil {
			return preparationError{err}
		}
		ctx = panelweb.WithNoticeLocaleContext(to, language)
		msg, err = draft.build(ctx)
		if err != nil {
			return preparationError{err}
		}
	}
	routes := notification.Routes{ChannelName: recipient}
	if queued {
		return s.queueMessage(ctx, msg, routes)
	}
	return notification.Send(ctx, msg, routes)
}
