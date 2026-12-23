package handlers

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/server/auth"
	"github.com/c3-oss/prosa/internal/server/rawstore"
)

// StorageHandler implements the StorageService Connect interface.
type StorageHandler struct {
	prosav1connect.UnimplementedStorageServiceHandler
	Raw *rawstore.Files
}

func NewStorageHandler(raw *rawstore.Files) *StorageHandler { return &StorageHandler{Raw: raw} }

func ownerOnly(ctx context.Context) error {
	if !auth.IsOwner(ctx) {
		return connect.NewError(connect.CodePermissionDenied, errors.New("owner context required"))
	}
	return nil
}

func (h *StorageHandler) GetStorage(ctx context.Context, _ *connect.Request[prosav1.GetStorageRequest]) (*connect.Response[prosav1.GetStorageResponse], error) {
	if err := ownerOnly(ctx); err != nil {
		return nil, err
	}
	out := &prosav1.GetStorageResponse{}
	held, err := h.Raw.Holdings(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	current, err := h.Raw.Current(ctx)
	var away *rawstore.Problem
	if errors.As(err, &away) {
		out.Trouble = troubleProto(away)
	} else if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	for _, p := range h.Raw.Places() {
		place := placeProto(p)
		place.Current = p == current
		for _, holding := range held {
			if holding.PlaceID != "" && holding.PlaceID == p.ID() {
				hold(place, holding)
			}
		}
		out.Places = append(out.Places, place)
	}
	for _, holding := range held {
		if h.Raw.ByID(holding.PlaceID) == nil {
			out.Places = append(out.Places, unsetPlace(holding))
		}
	}
	for kind, into := range map[string]**prosav1.StorageJob{rawstore.JobMove: &out.LastMove, rawstore.JobCheck: &out.LastCheck, rawstore.JobClean: &out.LastClean} {
		job, err := h.Raw.Last(ctx, kind)
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		*into = h.jobProto(job)
	}
	job, err := h.Raw.Active(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	out.Job = h.jobProto(job)
	troubles, total, err := h.Raw.Troubles(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	out.ProblemCount = total
	for _, t := range troubles {
		out.Problems = append(out.Problems, &prosav1.StorageProblem{SessionId: t.SessionID, Kind: t.Kind, Detail: t.Detail, Uri: t.URI, FoundAt: timestamppb.New(t.Found)})
	}
	if out.OldCopies, out.OldCopyBytes, err = h.Raw.Copies(ctx); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(out), nil
}

func (h *StorageHandler) GetStorageJob(ctx context.Context, req *connect.Request[prosav1.GetStorageJobRequest]) (*connect.Response[prosav1.GetStorageJobResponse], error) {
	if err := ownerOnly(ctx); err != nil {
		return nil, err
	}
	job, err := h.Raw.Job(ctx, req.Msg.Id)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if job == nil {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("no storage job %d", req.Msg.Id))
	}
	return connect.NewResponse(&prosav1.GetStorageJobResponse{Job: h.jobProto(job)}), nil
}

func (h *StorageHandler) named(ctx context.Context, name string) (*rawstore.Place, error) {
	if err := ownerOnly(ctx); err != nil {
		return nil, err
	}
	p, err := h.Raw.Named(name)
	if err != nil {
		return nil, connect.NewError(connect.CodeNotFound, err)
	}
	return p, nil
}

func (h *StorageHandler) TestStoragePlace(ctx context.Context, req *connect.Request[prosav1.TestStoragePlaceRequest]) (*connect.Response[prosav1.TestStoragePlaceResponse], error) {
	p, err := h.named(ctx, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	out := &prosav1.TestStoragePlaceResponse{}
	for _, s := range p.Test(ctx) {
		out.Steps = append(out.Steps, &prosav1.StorageTestStep{Name: s.Name, Took: durationpb.New(s.Took), Trouble: troubleProto(s.Err)})
	}
	return connect.NewResponse(out), nil
}

func (h *StorageHandler) PlanStorageMove(ctx context.Context, req *connect.Request[prosav1.PlanStorageMoveRequest]) (*connect.Response[prosav1.PlanStorageMoveResponse], error) {
	p, err := h.named(ctx, req.Msg.To)
	if err != nil {
		return nil, err
	}
	plan, err := h.Raw.PlanMove(ctx, p)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	out := &prosav1.PlanStorageMoveResponse{
		To: placeProto(p), Files: plan.Files, RawBytes: plan.Bytes, NeedBytes: plan.Need, AlreadyThere: plan.AlreadyThere,
		OutOfReach: plan.OutOfReach, Trouble: troubleProto(plan.Why), NewFilesThere: plan.NewFilesThere,
	}
	for _, holding := range plan.From {
		from := unsetPlace(holding)
		if p := h.Raw.ByID(holding.PlaceID); p != nil {
			from = placeProto(p)
			hold(from, holding)
		}
		out.From = append(out.From, from)
	}
	return connect.NewResponse(out), nil
}

func (h *StorageHandler) ChooseStoragePlace(ctx context.Context, req *connect.Request[prosav1.ChooseStoragePlaceRequest]) (*connect.Response[prosav1.ChooseStoragePlaceResponse], error) {
	p, err := h.named(ctx, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	for _, step := range p.Test(ctx) {
		if step.Err != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, step.Err)
		}
	}
	if err := h.Raw.Choose(ctx, p); err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&prosav1.ChooseStoragePlaceResponse{}), nil
}

func (h *StorageHandler) AcceptEmptyStoragePlace(ctx context.Context, req *connect.Request[prosav1.AcceptEmptyStoragePlaceRequest]) (*connect.Response[prosav1.AcceptEmptyStoragePlaceResponse], error) {
	p, err := h.named(ctx, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	if err := p.AcceptEmpty(ctx); err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	if _, err := h.Raw.Check(ctx, false); err != nil && !errors.Is(err, rawstore.ErrBusy) {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&prosav1.AcceptEmptyStoragePlaceResponse{}), nil
}

func (h *StorageHandler) StartStorageJob(ctx context.Context, req *connect.Request[prosav1.StartStorageJobRequest]) (*connect.Response[prosav1.StartStorageJobResponse], error) {
	if err := ownerOnly(ctx); err != nil {
		return nil, err
	}
	var job *rawstore.Job
	var err error
	switch req.Msg.Kind {
	case rawstore.JobMove:
		p, e := h.named(ctx, req.Msg.To)
		if e != nil {
			return nil, e
		}
		job, err = h.Raw.Move(ctx, p, req.Msg.RemoveOld)
	case rawstore.JobCheck:
		job, err = h.Raw.Check(ctx, req.Msg.Whole)
	case rawstore.JobClean:
		job, err = h.Raw.Clean(ctx)
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("there is no storage job of the kind %q", req.Msg.Kind))
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&prosav1.StartStorageJobResponse{Job: h.jobProto(job)}), nil
}

func (h *StorageHandler) SetStorageJobState(ctx context.Context, req *connect.Request[prosav1.SetStorageJobStateRequest]) (*connect.Response[prosav1.SetStorageJobStateResponse], error) {
	if err := ownerOnly(ctx); err != nil {
		return nil, err
	}
	switch req.Msg.State {
	case rawstore.Running, rawstore.Paused, rawstore.Stopped:
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("a job cannot be made %q", req.Msg.State))
	}
	if err := h.Raw.SetState(ctx, req.Msg.Id, req.Msg.State); err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&prosav1.SetStorageJobStateResponse{}), nil
}

func placeProto(p *rawstore.Place) *prosav1.StoragePlace {
	health := p.Health()
	out := &prosav1.StoragePlace{
		Name: p.Name, Kind: p.Kind, Where: p.Where, Address: p.Address, Variable: p.Var, Main: p.Main, Packed: p.Pack,
		Trouble: troubleProto(health.Problem), Latency: durationpb.New(health.Latency), CheckedAt: timestamppb.New(health.Checked),
	}
	if health.Free >= 0 {
		out.FreeBytes = &health.Free
	}
	return out
}

func hold(p *prosav1.StoragePlace, h rawstore.Holding) {
	p.Files, p.RawBytes, p.StoredBytes = h.Files, h.Bytes, h.Stored
}

// unsetPlace has files, and no setting names it.
func unsetPlace(h rawstore.Holding) *prosav1.StoragePlace {
	out := &prosav1.StoragePlace{Where: h.Address, Address: h.Address, Trouble: &prosav1.StorageTrouble{
		Kind: string(rawstore.Unset), Say: "This place is not set up anymore, so its files cannot be read.",
		Fix: "Add it to the settings of the server again, as PROSA_STORAGE_OLD.",
	}}
	hold(out, h)
	return out
}

func troubleProto(p *rawstore.Problem) *prosav1.StorageTrouble {
	if p == nil {
		return nil
	}
	out := &prosav1.StorageTrouble{Kind: string(p.Kind), Say: p.Say, Fix: p.Fix}
	if p.Err != nil {
		out.Cause = p.Err.Error()
	}
	return out
}

func (h *StorageHandler) jobProto(j *rawstore.Job) *prosav1.StorageJob {
	if j == nil {
		return nil
	}
	out := &prosav1.StorageJob{
		Id: j.ID, Kind: j.Kind, State: j.State, RemoveOld: j.RemoveOld, Whole: j.Whole, TotalFiles: j.TotalFiles, DoneFiles: j.DoneFiles,
		TotalBytes: j.TotalBytes, DoneBytes: j.DoneBytes, FailedFiles: j.Failed, FixedFiles: j.Fixed, Note: j.Note,
		CreatedAt: timestamppb.New(j.Created), Busy: durationpb.New(j.Busy),
	}
	if p := h.Raw.ByID(j.PlaceID); p != nil {
		out.Place = p.Name
	}
	if j.Finished != nil {
		out.FinishedAt = timestamppb.New(*j.Finished)
	}
	return out
}
