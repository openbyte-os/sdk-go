package transport

// RequestWorkspaceID Workspace UUID
const RequestWorkspaceID = "x-kx-workspace-id"

// RequestUserID User UID
const RequestUserID = "x-kx-user-id"

// RequestSignature Kubex Signature
const RequestSignature = "x-kx-signature"

// RequestTraceID Kubex request Trace ID
const RequestTraceID = "x-kx-trace-id"

// RequestSandbox is "1" on a call to a published API made with a sandbox
// credential. The app decides what a sandbox call does.
const RequestSandbox = "x-kx-sandbox"

// RequestUserIP User IP
const RequestUserIP = "x-kx-user-ip"

// RequestUserAgent User Agent
const RequestUserAgent = "x-kx-user-agent"

// RequestAuthorization Json Authorizations, [{"k":"permission-key","e":"A","r":"*"},"k":"permission-key-2","e":"D","r":"uid1"]
const RequestAuthorization = "x-kx-authorization"

// RequestAuthentication JSON access credentials, provided by the app e.g. {"accessToken":"xx"}
const RequestAuthentication = "x-kx-authentication"

// RequestWorkspaceHost The full workspace host the user is currently in
const RequestWorkspaceHost = "x-kx-workspace-host" // Host of the workspace, used for routing

// RequestBrands CSV of permitted brands
const RequestBrands = "x-kx-brands"

// RequestDepartments CSV of permitted departments
const RequestDepartments = "x-kx-departments"

// RequestChannels CSV of permitted channels
const RequestChannels = "x-kx-channels"

// RequestChannelDepartments CSV of channelID=departmentID for each channel in RequestChannels that belongs to a department
const RequestChannelDepartments = "x-kx-channel-departments"

// RequestDistributors CSV of permitted distributors
const RequestDistributors = "x-kx-distributors"

// RequestTeams CSV of the teams the user belongs to, as ID:Name resources
const RequestTeams = "x-kx-teams"

// RequestConfiguration JSON configuration data for the app k:v pairs
const RequestConfiguration = "x-kx-configuration"

// RequestCallerApp identifies the calling app in an RPC request
const RequestCallerApp = "x-kx-caller-app"

// RequestAppDefinition is the JSON app.PublicDefinition of another app, which Rubix
// sets only on requests to system apps: the app named by QueryLookupApp on a page
// request, or the calling app on an operation. Rubix never forwards a client's value.
const RequestAppDefinition = "x-kx-app-definition"

// RequestNotifyingApps is a JSON object mapping each workspace app the user can
// open whose definition declares notifications (vendor/app) to its name. Rubix
// sets it only on page requests to system apps and never forwards a client's value.
const RequestNotifyingApps = "x-kx-notifying-apps"

// QueryLookupApp is the query parameter naming the app (vendor/app) whose
// definition a system app's page request needs in RequestAppDefinition.
const QueryLookupApp = "kx-app"

// RequestAction is the key of the app.Action a request submits. Rubix sets it
// only after the submission passed CSRF and input validation.
const RequestAction = "x-kx-action"

const RequestEditorID = "x-kx-editor-id"
const RequestFetchStyle = "x-kx-fetch-style"
const RequestContextData = "x-kx-context-data"
const RequestActiveTab = "x-kx-active-tab"

// Period is an app's remembered time period, shared by its pages. An app sets it
// on a response to remember the period the user picked; Rubix sends the last one
// back on every request to that app.
const Period = "x-kx-period"

// ResponseDebug Debug object for the browser
const ResponseDebug = "x-kubex-debug"

// ResponseAlert alert text
const ResponseAlert = "x-kubex-alert"

// ResponseAlertInfo alert text
const ResponseAlertInfo = "x-kubex-alert-info"

// ResponseAlertSuccess alert text
const ResponseAlertSuccess = "x-kubex-alert-success"

// ResponseAlertWarning alert text
const ResponseAlertWarning = "x-kubex-alert-warning"

// ResponseAlertDanger alert text
const ResponseAlertDanger = "x-kubex-alert-danger"

// ResponseAppendElement append element to the DOM
const ResponseAppendElement = "x-kubex-append-element"

// ResponseActionStatus is the app.ActionStatus an action's StatusPath answers with
const ResponseActionStatus = "x-kubex-action-status"

// ResponseVanishElement vanish element from the DOM
const ResponseVanishElement = "x-kubex-vanish-element"

// ResponseCloseModal close modal
const ResponseCloseModal = "x-kubex-close-modal"

// ResponseBasisPx ideal viewport in pixels (not guaranteed)
const ResponseBasisPx = "x-kubex-basis-px"

// ResponseRemoveSelf remove self from the DOM
const ResponseRemoveSelf = "x-kubex-remove-self"

// ResponseRefresh refresh (self, referer or space-ID[#fragment])
const ResponseRefresh = "x-kubex-refresh"

// ResponseRefreshDataTable reload a data table's rows, leaving the page around
// it alone so the reader keeps their search, filters and page ("self" for the
// table the request came from, or a CSS selector)
const ResponseRefreshDataTable = "x-kubex-refresh-data-table"

// ResponseForwardUri forward the browser to a new URI
const ResponseForwardUri = "x-kubex-forward-uri"

// ResponseForwardGaid sets the gaid for the forward URI
const ResponseForwardGaid = "x-kubex-forward-gaid" // GAID of the forward URI

// ResponseCount item count
const ResponseCount = "x-kubex-count"

// ResponseColor item color
const ResponseColor = "x-kubex-color"

// ResponseClearValue clear the value of an input field
const ResponseClearValue = "x-kubex-clear-value"

const RequestPreferredLabels = "x-kx-preferred-labels"
const RequestConnectionID = "x-kx-connection-id"
const RequestConnectionToken = "x-kx-connection-token"

// RequestConnections JSON []Connection: the vendor links the app declared in
// its definition and that exist for this workspace and user.
const RequestConnections = "x-kx-connections"

// RequestConnectionBrands JSON []ConnectionBrand: the workspace's brands and
// the account each has, for the providers the app declared that take an
// account per brand.
const RequestConnectionBrands = "x-kx-connection-brands"

// RequestServiceKey selects a workspace-specific instance returned by the
// provider's discovery endpoint. It is an identifier, never an API credential.
const RequestServiceKey = "x-kx-service-key"
