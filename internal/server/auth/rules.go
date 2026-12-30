package auth

// Level is what the panel must know about a person before a call goes through.
type Level int

const (
	// NoPanel refuses the panel.
	NoPanel Level = iota
	// PanelItself is the panel alone, before it knows who is there.
	PanelItself
	// AnyPerson is a person, also without an organization.
	AnyPerson
	// Member is a person in the organization they name.
	Member
	Admin
	Owner
	// Founder is the person who runs the server, also without an organization.
	Founder
)

// Rule says who may call a procedure. What they get there depends on Scope.
type Rule struct {
	// Public needs no credentials.
	Public bool
	Panel  Level
	Device bool
	App    bool
}

// Rules has every procedure and route of the server. One without a rule is
// refused. docs/architecture/access.md has the same table for people.
var Rules = map[string]Rule{
	"/prosa.v1.HealthService/Check": {Public: true},

	"/prosa.v1.AuthService/BeginLogin":      {Public: true},
	"/prosa.v1.AuthService/ExchangeCode":    {Public: true},
	"/prosa.v1.AuthService/GetLoginRequest": {Panel: Member},
	"/prosa.v1.AuthService/ApproveLogin":    {Panel: Member},
	"/prosa.v1.AuthService/Whoami":          {Device: true},

	"/prosa.v1.SessionsService/List":         {Panel: Member, Device: true},
	"/prosa.v1.SessionsService/Search":       {Panel: Member, Device: true},
	"/prosa.v1.SessionsService/Get":          {Panel: Member, Device: true},
	"/prosa.v1.SessionsService/GetRaw":       {Panel: Member, Device: true},
	"/prosa.v1.SessionsService/ListChildren": {Panel: Member, Device: true},
	"/prosa.v1.SessionsService/SetPrivate":   {Panel: Member},
	"/prosa.v1.SessionsService/Push":         {Device: true},
	"/prosa.v1.SessionsService/PushChunk":    {Device: true},
	"/prosa.v1.SessionsService/Manifest":     {Device: true},
	"/prosa.v1.SessionsService/ConfirmRaw":   {Device: true},

	"/prosa.v1.AnalyticsService/GetReport": {Panel: Member, Device: true, App: true},

	"/prosa.v1.DevicesService/List":   {Panel: Member, Device: true},
	"/prosa.v1.DevicesService/Rename": {Panel: Member, Device: true},
	"/prosa.v1.DevicesService/Revoke": {Panel: Member, Device: true},

	"/prosa.v1.AppTokensService/Create": {Panel: Member},
	"/prosa.v1.AppTokensService/List":   {Panel: Member},
	"/prosa.v1.AppTokensService/Revoke": {Panel: Member},

	"/prosa.v1.PreferencesService/Get":    {Panel: AnyPerson},
	"/prosa.v1.PreferencesService/Set":    {Panel: AnyPerson},
	"/prosa.v1.PreferencesService/Delete": {Panel: AnyPerson},

	"/prosa.v1.OrganizationsService/SignIn":             {Panel: PanelItself},
	"/prosa.v1.OrganizationsService/ListAccounts":       {Panel: PanelItself},
	"/prosa.v1.OrganizationsService/LookAtInvitation":   {Panel: PanelItself},
	"/prosa.v1.OrganizationsService/Me":                 {Panel: AnyPerson},
	"/prosa.v1.OrganizationsService/SetName":            {Panel: AnyPerson},
	"/prosa.v1.OrganizationsService/AnswerInvitation":   {Panel: AnyPerson},
	"/prosa.v1.OrganizationsService/Get":                {Panel: Member},
	"/prosa.v1.OrganizationsService/ListActivity":       {Panel: Member},
	"/prosa.v1.OrganizationsService/Leave":              {Panel: Member},
	"/prosa.v1.OrganizationsService/PutAwayNewViewers":  {Panel: Member},
	"/prosa.v1.OrganizationsService/Rename":             {Panel: Admin},
	"/prosa.v1.OrganizationsService/Invite":             {Panel: Admin},
	"/prosa.v1.OrganizationsService/WithdrawInvitation": {Panel: Admin},
	"/prosa.v1.OrganizationsService/UpdatePerson":       {Panel: Admin},
	"/prosa.v1.OrganizationsService/RemovePerson":       {Panel: Admin},
	"/prosa.v1.OrganizationsService/SaveTeam":           {Panel: Admin},
	"/prosa.v1.OrganizationsService/DeleteTeam":         {Panel: Admin},
	"/prosa.v1.OrganizationsService/SetAccess":          {Panel: Admin},
	"/prosa.v1.OrganizationsService/Create":             {Panel: AnyPerson},
	"/prosa.v1.OrganizationsService/DeleteSessions":     {Panel: Owner},
	"/prosa.v1.OrganizationsService/Delete":             {Panel: Owner},

	"/prosa.v1.StorageService/GetStorage":         {Panel: Founder},
	"/prosa.v1.StorageService/GetStorageJob":      {Panel: Founder},
	"/prosa.v1.StorageService/TestStoragePlace":   {Panel: Founder},
	"/prosa.v1.StorageService/PlanStorageMove":    {Panel: Founder},
	"/prosa.v1.StorageService/ChooseStoragePlace": {Panel: Founder},
	"/prosa.v1.StorageService/AcceptStoragePlace": {Panel: Founder},
	"/prosa.v1.StorageService/StartStorageJob":    {Panel: Founder},
	"/prosa.v1.StorageService/SetStorageJobState": {Panel: Founder},
	"/prosa.v1.StorageService/SetStorageRoutine":  {Panel: Founder},
	"/prosa.v1.StorageService/AcceptStorageLoss":  {Panel: Founder},

	"/sse/events": {Panel: Member},
}
