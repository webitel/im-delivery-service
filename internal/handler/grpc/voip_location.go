package grpc

import (
	"context"
	"errors"
	"time"

	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"

	voippb "github.com/webitel/im-delivery-service/gen/go/voip/v1"
	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/service"
)

// VoipLocationHandler implements voip.v1.Location: the VoIP PUSH (incoming calls).
//
// NOT registered on the gRPC server (see module.go): the PUSH is driven by the
// OpenSIPS E_IM_PUSH_* events (internal/handler/amqp/listener_voip.go) ; no caller yet.
// Service-to-service ONLY when registered: NOT to be exposed via im-gateway-service.
type VoipLocationHandler struct {
	voippb.UnimplementedLocationServer

	pusher service.VoipPusher
}

var _ voippb.LocationServer = (*VoipLocationHandler)(nil)

func NewVoipLocationHandler(pusher service.VoipPusher) *VoipLocationHandler {
	return &VoipLocationHandler{pusher: pusher}
}

// PushOriginate implements voip.v1.Location.
func (h *VoipLocationHandler) PushOriginate(ctx context.Context, req *voippb.PushOriginateRequest) (*voippb.BatchPushResponse, error) {
	to, err := VoipPeerFromProto(req.GetTo())
	if err != nil {
		return nil, grpcstatus.Error(codes.InvalidArgument, err.Error())
	}

	report, err := h.pusher.PushOriginate(ctx, &model.VoipCall{
		Dc:      req.GetDc(),
		CallId:  req.GetCallId(),
		To:      to,
		From:    model.VoipCallerID{ID: req.GetFrom().GetId(), Name: req.GetFrom().GetName()},
		Video:   req.GetVideo(),
		Timeout: time.Duration(req.GetTimeout()) * time.Second,
		Var:     req.GetVar(),
	})
	if err != nil {
		return nil, voipStatusError(err)
	}

	return batchPushResponse(report), nil
}

// PushCancel implements voip.v1.Location.
func (h *VoipLocationHandler) PushCancel(ctx context.Context, req *voippb.PushCancelRequest) (*voippb.BatchPushResponse, error) {
	to, err := VoipPeerFromProto(req.GetTo())
	if err != nil {
		return nil, grpcstatus.Error(codes.InvalidArgument, err.Error())
	}

	report, err := h.pusher.PushCancel(ctx, &model.VoipCancel{
		Dc:              req.GetDc(),
		CallId:          req.GetCallId(),
		To:              to,
		Reason:          model.VoipCancelReason(req.GetReason().String()),
		ExceptSessionID: req.GetExceptSessionId(),
	})
	if err != nil {
		return nil, voipStatusError(err)
	}

	return batchPushResponse(report), nil
}

// VoipPeerFromProto maps the callee ; [id] / [user.id]: the AOR base64url(uuid) -or- the UUID.
func VoipPeerFromProto(in *voippb.InputPeer) (model.VoipPeer, error) {
	switch kind := in.GetKind().(type) {
	case *voippb.InputPeer_Id:
		id, ok := model.ParseVoipUserID(kind.Id)
		if !ok {
			return model.VoipPeer{}, errors.New("to.id: invalid")
		}

		return model.VoipPeer{ContactID: id}, nil
	case *voippb.InputPeer_User:
		id, ok := model.ParseVoipUserID(kind.User.GetId())
		if !ok {
			return model.VoipPeer{}, errors.New("to.user.id: invalid")
		}

		return model.VoipPeer{ContactID: id, AppID: kind.User.GetApp()}, nil
	case *voippb.InputPeer_SessionId:
		return model.VoipPeer{SessionID: kind.SessionId}, nil
	}

	return model.VoipPeer{}, errors.New("to: required")
}

func voipStatusError(err error) error {
	switch {
	case errors.Is(err, service.ErrVoipInvalid):
		return grpcstatus.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		return grpcstatus.Error(codes.DeadlineExceeded, err.Error())
	case errors.Is(err, context.Canceled):
		return grpcstatus.Error(codes.Canceled, err.Error())
	}

	return grpcstatus.Error(codes.Unavailable, err.Error())
}

func batchPushResponse(report *service.VoipPushReport) *voippb.BatchPushResponse {
	res := &voippb.BatchPushResponse{Data: make([]*voippb.PushResponse, 0, len(report.Results))}

	for _, r := range report.Results {
		item := &voippb.PushResponse{MessageId: r.MessageID, SessionId: r.SessionID, Device: r.SessionName}

		if r.Err == nil {
			item.Status = &voippb.PushResponse_Success{Success: true}
			res.Success++
		} else {
			item.Status = &voippb.PushResponse_Failure{Failure: &status.Status{
				Code:    int32(voipDeviceCode(r.Err)), //nolint:gosec // grpc codes
				Message: r.Err.Error(),
			}}
			res.Failure++
		}

		res.Data = append(res.Data, item)
	}

	return res
}

// voipDeviceCode : the single device failure code.
func voipDeviceCode(err error) codes.Code {
	switch {
	case errors.Is(err, model.ErrVoipTokenInvalid):
		return codes.NotFound // the token is gone: re-register
	case errors.Is(err, model.ErrVoipNoToken), errors.Is(err, service.ErrVoipNoSender),
		errors.Is(err, model.ErrVoipConfig):
		return codes.FailedPrecondition
	case errors.Is(err, model.ErrVoipRejected):
		return codes.InvalidArgument
	case errors.Is(err, context.DeadlineExceeded):
		return codes.DeadlineExceeded
	}

	return codes.Unavailable
}
