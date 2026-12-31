package harness

// Direct is a Crew's agent run without a terminal
// (docs/plans/native-app-2026-12-30.md): one long process whose stdin and
// stdout carry the harness's own data channel, one JSON document per line.
// A host process (internal/crewhost) holds the pipes; a DirectConn knows
// what the lines mean. The conn does no I/O, starts no goroutine and reads
// no clock: every method returns the lines to write next, so a recorded
// conversation is a whole test.
//
// The host calls a conn from one goroutine at a time.

// DirectAgent is a harness that can be run this way.
type DirectAgent interface {
	// Direct is how to run, over pipes, the launch Launcher.Build made for
	// a Crew: a fresh session, or the resumed one the launch names. It
	// starts nothing and writes nothing, and refuses a launch it cannot
	// carry. spawn asks it before it touches the old agent, for that
	// refusal alone; the host asks again once the old agent has ended, and
	// uses that Conn. So it may read what the harness keeps of the session
	// a launch resumes.
	Direct(spec DirectSpec) (DirectLaunch, error)
}

// DirectSpec is one launch to run over pipes.
type DirectSpec struct {
	// Launch is LaunchSpec.Args.
	Launch []string
	// Cwd is the absolute directory the agent runs in.
	Cwd string
}

// DirectLaunch is one agent process to start and the conversation with it.
type DirectLaunch struct {
	// Args are the argv after the program.
	Args []string
	// Env is set over the launch's own environment.
	Env  []EnvVar
	Conn DirectConn
	// Omitted names, in words for the captain, each part of the launch
	// this channel cannot carry ("--effort high"): the agent runs without
	// it, and mate says so.
	Omitted []string
}

// DirectMessage is one message for an agent.
type DirectMessage struct {
	// ID is a UUID that stays the message's own however often it is given.
	ID   string
	Text string
	// Again: an earlier process of this Crew was given the message and
	// died before it said it had taken it. A conn that resumes a session
	// looks for it there first, and when the session has it reports
	// DirectTook without giving it a second time.
	Again bool
}

// DirectConn is the conversation with one agent process. Every message
// given to it ends in one DirectTook or one DirectRefused with its ID,
// unless the process ends first.
type DirectConn interface {
	// Open is what is written first. The session is open once a
	// DirectOpened event was read; a Say before that is kept by the conn
	// and written when it can be.
	Open() [][]byte
	// Say gives the agent a message: it starts a turn, or joins the one
	// that runs at the agent's next step. A message that lost the race
	// against the end of the turn it was to join starts the next one; the
	// caller never hears of it.
	Say(m DirectMessage) [][]byte
	// Interrupt ends the running turn and what it runs in the foreground.
	// With no turn running it writes nothing, nor while one is being
	// started, where a conn may send it once the turn has. The DirectTurnEnd
	// that follows comes once those commands have ended too.
	Interrupt() [][]byte
	// Stop is Interrupt for an agent that is about to be ended: from here
	// on it is given nothing more. A turn that starts all the same is
	// interrupted too, and a message still kept by the conn is never
	// written, so it gets no DirectTook and is its caller's to keep; one
	// already on its way may still be taken. A later Say writes nothing.
	Stop() [][]byte
	// Read is one line of the agent's stdout: what it says happened, and
	// the lines to answer with. A line that is not of the protocol is
	// neither.
	Read(line []byte) (events []DirectEvent, answer [][]byte)
}

// DirectInterrupted is the Text of a DirectTurnEnd whose turn Interrupt ended:
// a person's doing, not a failure of the agent's.
const DirectInterrupted = "the turn was interrupted"

// DirectEventKind names what a DirectEvent reports.
type DirectEventKind string

const (
	// DirectOpened: the session is open. SessionID and Model are set.
	DirectOpened DirectEventKind = "opened"
	// DirectTook: the agent has the message ID.
	DirectTook DirectEventKind = "took"
	// DirectTurn: a turn started. One the agent starts itself, when work
	// it left running ends, is reported the same way.
	DirectTurn DirectEventKind = "turn"
	// DirectSaid: the agent said Text, a whole message.
	DirectSaid DirectEventKind = "said"
	// DirectStep: the agent called a tool, Call.
	DirectStep DirectEventKind = "step"
	// DirectStepEnd: the call Result names finished.
	DirectStepEnd DirectEventKind = "step_end"
	// DirectTurnEnd: the turn ended, one for each DirectTurn: a message
	// that joined a turn has no end of its own. Failed says it did not end
	// on its own terms, and Text why. The agent takes the next message.
	DirectTurnEnd DirectEventKind = "turn_end"
	// DirectBackground: Count pieces of work a turn left running are
	// running now; they wake the agent when they end.
	DirectBackground DirectEventKind = "background"
	// DirectNeeds: the agent cannot go on without a person. Need says
	// what for and Text is the harness's own words.
	DirectNeeds DirectEventKind = "needs"
	// DirectRefused: the agent answered a request with an error, Text. ID
	// is the message it was about, if it was about one: that message was
	// not taken. With no ID before DirectOpened, the session did not open.
	DirectRefused DirectEventKind = "refused"
)

// DirectNeed is what an agent waits on a person for.
type DirectNeed string

const (
	// NeedSignIn: the harness has no valid login.
	NeedSignIn DirectNeed = "sign_in"
	// NeedQuota: the account's allowance or rate limit is used up.
	NeedQuota DirectNeed = "quota"
	// NeedAnswer: the harness itself asked something only a person may
	// answer. The conn has already told it nobody is there.
	NeedAnswer DirectNeed = "answer"
)

// DirectEvent is one thing an agent process reported.
type DirectEvent struct {
	Kind      DirectEventKind
	ID        string
	Text      string
	SessionID string
	Model     string
	Call      ToolCall
	Result    ToolResult
	Failed    bool
	Count     int
	Need      DirectNeed
}
