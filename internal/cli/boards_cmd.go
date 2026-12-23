package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/projectid"
	"github.com/c3-oss/prosa/internal/runs"
)

// remoteBoards is a connection to the boards on the server as this machine.
type remoteBoards struct {
	*remoteRuns
	boards prosav1connect.BoardsServiceClient
	crew   prosav1connect.AgentsServiceClient
}

func openBoards() (*remoteBoards, error) {
	r, err := openRuns()
	if err != nil {
		return nil, err
	}
	a, err := loggedIn()
	if err != nil {
		return nil, err
	}
	return &remoteBoards{remoteRuns: r, boards: rpc.Boards(a.Server, a.Token), crew: rpc.Agents(a.Server, a.Token)}, nil
}

func newBoardsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "boards",
		Short: "List the boards of your projects",
		Long: "A board has the cards of one project. People and agents work on them.\n\n" +
			"  prosa boards              all boards\n" +
			"  prosa boards new <name>   make one for the project that you are in\n" +
			"  prosa cards               the cards of this project",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := openBoards()
			if err != nil {
				return err
			}
			return r.listBoards(rpc.ContextOrBackground(cmd.Context()))
		},
	}
	cmd.AddCommand(newBoardsNewCmd(), newBoardsSetCmd())
	return cmd
}

func (r *remoteBoards) all(ctx context.Context) ([]*prosav1.Board, error) {
	res, err := r.boards.ListBoards(ctx, connect.NewRequest(&prosav1.ListBoardsRequest{}))
	if err != nil {
		return nil, said(err)
	}
	return res.Msg.Boards, nil
}

func (r *remoteBoards) listBoards(ctx context.Context) error {
	list, err := r.all(ctx)
	if err != nil {
		return err
	}
	if g.JSON {
		for _, b := range list {
			if err := printRunJSON(b); err != nil {
				return err
			}
		}
		return nil
	}
	if len(list) == 0 && IsInteractive() {
		fmt.Fprintln(os.Stdout, "There are no boards yet. Make one for the project that you are in: prosa boards new <name>")
		return nil
	}
	names := r.names(ctx)
	rows := make([][]render.TableCell, 0, len(list))
	for _, b := range list {
		open := int32(0)
		for i, n := range b.Counts {
			if i < len(boards.Columns) && boards.Columns[i] != boards.Done {
				open += n
			}
		}
		needs := render.TableCell{Text: fmt.Sprint(b.NeedsYou), Style: render.StyleMuted}
		if b.NeedsYou > 0 {
			needs.Style = render.StyleActive
		}
		where := placeOf(b, names)
		if IsInteractive() {
			where = oneLine(where, max(20, TerminalWidth()-60))
		}
		rows = append(rows, []render.TableCell{
			{Text: b.Id, Style: render.StyleAccent},
			{Text: oneLine(b.Name, 24), Style: render.StyleProject},
			render.Cell(fmt.Sprint(open)), render.Cell(fmt.Sprint(b.Working)), needs,
			{Text: where, Style: render.StyleMuted},
		})
	}
	return render.Table(os.Stdout, []render.TableColumn{
		{Header: "board"}, {Header: "name"}, {Header: "open", Right: true}, {Header: "working", Right: true}, {Header: "needs you", Right: true}, {Header: "agents work in"},
	}, rows, IsInteractive())
}

// placeOf says where the agents of a board work.
func placeOf(b *prosav1.Board, names map[string]*prosav1.Machine) string {
	if b.Folder == "" {
		return "-"
	}
	name := b.DeviceId
	if m := names[b.DeviceId]; m != nil {
		name = m.Name
	}
	return b.Folder + " on " + name
}

type placeFlags struct{ on, in string }

func (f *placeFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.on, "on", "", "the machine where its agents work (this one, when it takes runs)")
	cmd.Flags().StringVar(&f.in, "in", "", "the project or folder where they work (where you are now)")
}

// place finds the machine and the folder in the way that "prosa run" does.
func (r *remoteBoards) place(ctx context.Context, f placeFlags) (*prosav1.Machine, string, error) {
	res, err := r.runs.ListMachines(ctx, connect.NewRequest(&prosav1.ListMachinesRequest{}))
	if err != nil {
		return nil, "", said(err)
	}
	m, err := pickMachine(res.Msg.Machines, f.on, r.device)
	if err != nil {
		return nil, "", err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, "", err
	}
	folder, err := pickFolder(m, f.in, cwd, m.DeviceId == r.device)
	return m, folder, err
}

func newBoardsNewCmd() *cobra.Command {
	var f placeFlags
	cmd := &cobra.Command{
		Use:   "new <name>",
		Short: "Make a board for a project",
		Long: "Makes a board. Its agents work in the project that you are in, or where --on and --in say.\n" +
			"When agents may not work there, you still get the board, and choose the place later with\n" +
			"prosa boards set.",
		Example: "  prosa boards new \"Bird Radio\"\n  prosa boards new Dungeon --on workshop --in dungeon",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := openBoards()
			if err != nil {
				return err
			}
			ctx := rpc.ContextOrBackground(cmd.Context())
			req := &prosav1.SaveBoardRequest{Name: strings.Join(args, " "), RequestId: rand.Text()}
			m, folder, why := r.place(ctx, f)
			if why == nil {
				req.DeviceId, req.Folder = m.DeviceId, folder
			} else if f.on != "" || f.in != "" {
				return why
			} else if cwd, err := os.Getwd(); err == nil { // its repository is enough to find it by
				if id := projectid.Resolve(cwd); id.Remote != nil {
					req.Remote = *id.Remote
				}
			}
			res, err := r.boards.SaveBoard(ctx, connect.NewRequest(req))
			if err != nil {
				return said(err)
			}
			if g.JSON {
				return printRunJSON(res.Msg.Board)
			}
			b := res.Msg.Board
			fmt.Fprintf(os.Stdout, "Made the board %s.\n", b.Id)
			if why == nil {
				fmt.Fprintf(os.Stdout, "Its agents work in %s on %s.\n", render.AbbreviateHome(b.Folder), m.Name)
			} else {
				fmt.Fprintf(os.Stdout, "It has no place for agents yet: %s.\nThen choose one: prosa boards set %s --in <folder>\n", why, b.Id)
			}
			fmt.Fprintf(os.Stdout, "Add a card: prosa cards add \"…\" --board %s\n", b.Id)
			return nil
		},
	}
	f.register(cmd)
	return cmd
}

func newBoardsSetCmd() *cobra.Command {
	var (
		f    placeFlags
		name string
	)
	cmd := &cobra.Command{
		Use:     "set <board>",
		Short:   "Change the name of a board, or where its agents work",
		Example: "  prosa boards set dungeon --on workshop --in dungeon\n  prosa boards set dungeon --name \"The Dungeon\"",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if name == "" && f.on == "" && f.in == "" {
				return errors.New("say what to change, with --name, --on or --in")
			}
			r, err := openBoards()
			if err != nil {
				return err
			}
			ctx := rpc.ContextOrBackground(cmd.Context())
			b, err := r.board(ctx, args[0])
			if err != nil {
				return err
			}
			req := &prosav1.SaveBoardRequest{Id: b.Id, Name: orWords(name, b.Name), DeviceId: b.DeviceId, Folder: b.Folder, Remote: b.Remote}
			if f.on != "" || f.in != "" {
				m, folder, err := r.place(ctx, f)
				if err != nil {
					return err
				}
				req.DeviceId, req.Folder = m.DeviceId, folder
			}
			res, err := r.boards.SaveBoard(ctx, connect.NewRequest(req))
			if err != nil {
				return said(err)
			}
			if g.JSON {
				return printRunJSON(res.Msg.Board)
			}
			fmt.Fprintf(os.Stdout, "Saved. Agents of %s work in: %s\n", res.Msg.Board.Name, placeOf(res.Msg.Board, r.names(ctx)))
			return nil
		},
	}
	f.register(cmd)
	cmd.Flags().StringVar(&name, "name", "", "a new name")
	return cmd
}

// board finds a board by its ID or its name. Without one, it is the board of
// the project that somebody stands in.
func (r *remoteBoards) board(ctx context.Context, want string) (*prosav1.Board, error) {
	list, err := r.all(ctx)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, errors.New("there are no boards yet. Make one for the project that you are in: prosa boards new <name>")
	}
	ids := make([]string, 0, len(list))
	for _, b := range list {
		ids = append(ids, b.Id)
	}
	if want != "" {
		if at := slices.IndexFunc(list, func(b *prosav1.Board) bool { return b.Id == strings.ToLower(want) }); at >= 0 {
			return list[at], nil
		}
		if at := slices.IndexFunc(list, func(b *prosav1.Board) bool { return strings.EqualFold(b.Name, want) }); at >= 0 {
			return list[at], nil
		}
		return nil, fmt.Errorf("there is no board %s. There is: %s", want, strings.Join(ids, ", "))
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if b := boardOf(list, cwd, r.device); b != nil {
		return b, nil
	}
	return nil, fmt.Errorf("this folder has no board. Say which one you mean (%s), or make one here: prosa boards new <name>", strings.Join(ids, ", "))
}

// boardOf is the board of the project in a folder: the one of the same
// repository, or else of the nearest folder on this machine.
func boardOf(list []*prosav1.Board, cwd, device string) *prosav1.Board {
	if id := projectid.Resolve(cwd); id.Remote != nil {
		want := render.NormalizeRemote(*id.Remote)
		if at := slices.IndexFunc(list, func(b *prosav1.Board) bool { return b.Remote != "" && render.NormalizeRemote(b.Remote) == want }); at >= 0 {
			return list[at]
		}
	}
	if real, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = real
	}
	var best *prosav1.Board
	for _, b := range list {
		if b.DeviceId == device && b.Folder != "" && runs.Below(cwd, b.Folder) && (best == nil || len(b.Folder) > len(best.Folder)) {
			best = b
		}
	}
	return best
}

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(300 * time.Millisecond):
		return nil
	}
}
