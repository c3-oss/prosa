package handlers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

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
			if holding.Place == p {
				hold(place, holding)
			}
		}
		out.Places = append(out.Places, place)
	}
	for _, holding := range held {
		if holding.Place == nil {
			out.Places = append(out.Places, unsetPlace(holding))
		}
	}
	if err := h.tellJobs(ctx, out); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := h.tellFiles(ctx, out, current); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(out), nil
}

const checksShown = 10

func (h *StorageHandler) tellJobs(ctx context.Context, out *prosav1.GetStorageResponse) error {
	move, err := h.Raw.Last(ctx, rawstore.JobMove)
	if err != nil {
		return err
	}
	clean, err := h.Raw.Last(ctx, rawstore.JobClean)
	if err != nil {
		return err
	}
	checks, err := h.Raw.Checks(ctx, checksShown)
	if err != nil {
		return err
	}
	active, err := h.Raw.Active(ctx)
	if err != nil {
		return err
	}
	routine, err := h.Raw.Routine(ctx)
	if err != nil {
		return err
	}
	out.LastMove, out.LastClean, out.Job = h.jobProto(move), h.jobProto(clean), h.jobProto(active)
	out.Routine = &prosav1.StorageRoutine{Every: routine.Every, Reads: string(routine.Reads), Next: whenProto(routine.Next)}
	var last time.Time
	for _, job := range append(checks, move) {
		// A move that found files there already has not read those.
		if job != nil && job.State == rawstore.Done && (job.Kind == rawstore.JobCheck || job.Unread == 0) && job.Created.After(last) {
			last = job.Created
		}
	}
	for _, job := range checks {
		out.Checks = append(out.Checks, h.jobProto(job))
	}
	if !last.IsZero() {
		out.NewerFiles, err = h.Raw.StoredSince(ctx, last)
	}
	return err
}

func (h *StorageHandler) tellFiles(ctx context.Context, out *prosav1.GetStorageResponse, current *rawstore.Place) error {
	troubles, total, err := h.Raw.Troubles(ctx)
	if err != nil {
		return err
	}
	losses, lost, err := h.Raw.Losses(ctx)
	if err != nil {
		return err
	}
	out.Problems, out.ProblemCount, out.Losses, out.LossCount = problemsProto(troubles), total, problemsProto(losses), lost
	if out.OldCopies, out.OldCopyBytes, err = h.Raw.Copies(ctx); err != nil || current == nil {
		return err
	}
	outlook, err := h.Raw.Outlook(ctx, current)
	if err != nil {
		return err
	}
	if out.RoomLow = outlook.Low; outlook.Days >= 0 {
		out.RoomDays = &outlook.Days
	}
	return nil
}

func problemsProto(list []rawstore.Trouble) (out []*prosav1.StorageProblem) {
	for _, t := range list {
		out = append(out, problemProto(t))
	}
	return out
}

func problemProto(t rawstore.Trouble) *prosav1.StorageProblem {
	return &prosav1.StorageProblem{
		SessionId: t.SessionID, Kind: t.Kind, Detail: t.Detail, Uri: t.URI, FoundAt: timestamppb.New(t.Found),
		NoSender: string(t.NoSender), ToldAt: whenProto(t.Told), AskedAt: whenProto(t.Asked), AcceptedAt: whenProto(t.Accepted),
	}
}

func whenProto(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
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
		return nil, troubled(connect.CodeNotFound, err, &prosav1.StorageTrouble{Kind: "unknown"})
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
		if p := holding.Place; p != nil {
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
	if err := h.Raw.Choose(ctx, p); err != nil {
		return nil, storageRefused(err)
	}
	return connect.NewResponse(&prosav1.ChooseStoragePlaceResponse{}), nil
}

func (h *StorageHandler) AcceptStoragePlace(ctx context.Context, req *connect.Request[prosav1.AcceptStoragePlaceRequest]) (*connect.Response[prosav1.AcceptStoragePlaceResponse], error) {
	p, err := h.named(ctx, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	if _, err := p.Accept(ctx); err != nil {
		return nil, storageRefused(err)
	}
	return connect.NewResponse(&prosav1.AcceptStoragePlaceResponse{}), nil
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
		reads := rawstore.Reads(req.Msg.Reads)
		if reads != rawstore.ReadAll && reads != rawstore.ReadNear && reads != rawstore.ReadNone {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("a check cannot read %q", reads))
		}
		job, err = h.Raw.Check(ctx, reads)
	case rawstore.JobClean:
		job, err = h.Raw.Clean(ctx)
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("there is no storage job of the kind %q", req.Msg.Kind))
	}
	if err != nil {
		return nil, storageRefused(err)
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
		return nil, storageRefused(err)
	}
	return connect.NewResponse(&prosav1.SetStorageJobStateResponse{}), nil
}

func (h *StorageHandler) SetStorageRoutine(ctx context.Context, req *connect.Request[prosav1.SetStorageRoutineRequest]) (*connect.Response[prosav1.SetStorageRoutineResponse], error) {
	if err := ownerOnly(ctx); err != nil {
		return nil, err
	}
	every, reads := req.Msg.Every, rawstore.Reads(req.Msg.Reads)
	if !slices.Contains([]string{rawstore.Weekly, rawstore.Monthly, rawstore.Never}, every) || (reads != rawstore.ReadAll && reads != rawstore.ReadNear) {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("a check cannot begin every %q and read %q", every, reads))
	}
	if err := h.Raw.SetRoutine(ctx, every, reads); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&prosav1.SetStorageRoutineResponse{}), nil
}

func (h *StorageHandler) AcceptStorageLoss(ctx context.Context, req *connect.Request[prosav1.AcceptStorageLossRequest]) (*connect.Response[prosav1.AcceptStorageLossResponse], error) {
	if err := ownerOnly(ctx); err != nil {
		return nil, err
	}
	if len(req.Msg.SessionIds) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, missingFields("session_ids"))
	}
	if err := h.Raw.AcceptLoss(ctx, req.Msg.SessionIds); err != nil {
		return nil, storageRefused(err)
	}
	return connect.NewResponse(&prosav1.AcceptStorageLossResponse{}), nil
}

func storageRefused(err error) error {
	return troubled(connect.CodeFailedPrecondition, err, troubleProto(rawstore.AsProblem(err)))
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
	p.Files, p.RawBytes, p.StoredBytes, p.BadFiles, p.LostFiles = h.Files, h.Bytes, h.Stored, h.Bad, h.Lost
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
		Id: j.ID, Kind: j.Kind, State: j.State, RemoveOld: j.RemoveOld, Reads: string(j.Reads), TotalFiles: j.TotalFiles, DoneFiles: j.DoneFiles,
		TotalBytes: j.TotalBytes, DoneBytes: j.DoneBytes, FailedFiles: j.Failed, FixedFiles: j.Fixed, KeptFiles: j.Kept, UnreadFiles: j.Unread, LostFiles: j.Lost, MissedFiles: j.Missed, Note: j.Note, NoteKind: j.NoteKind,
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
