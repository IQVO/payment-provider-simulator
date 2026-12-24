package mcp_test

import (
	"context"
	"errors"

	inboundmcp "github.com/IQVO/payment-provider-simulator/internal/adapters/inbound/mcp"
	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
	"github.com/IQVO/payment-provider-simulator/internal/application/views"
)

var errInfra = errors.New("dial postgres://user:secret@db:5432/pps: connection refused")

type failingReader struct{}

func (failingReader) Execute(context.Context, string) (views.Hold, error) {
	return views.Hold{}, errInfra
}

type failingMinter struct{}

func (failingMinter) Execute(context.Context, usecases.IssueTokenInput) (views.Answer, error) {
	return views.Answer{}, errInfra
}

func inboundmcpDepsFailing() inboundmcp.Deps {
	return inboundmcp.Deps{GetAuthorization: failingReader{}, IssueToken: failingMinter{}}
}
