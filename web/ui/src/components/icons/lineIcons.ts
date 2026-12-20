import { c, dot, icon, p, r, solid } from "./draw";

/**
 * The app's one family of icons (ui-details 35, design/icons): lines on a 24
 * grid, 1.5 pixels wide at any size (./stroke.ts), round ends and joins, no
 * fill, in the colour of the text around them. The hand-drawn icons in the
 * components are drawn the same way.
 *
 * These stand in for Element Plus's icons under the same names, so a page
 * changes its import line and nothing else: `import { Close } from
 * "@/components/icons/lineIcons"`. They render a bare <svg> that takes its
 * size from what holds it (1em inside <el-icon>, the slot of a PgButton), as
 * Element's did. Element's own controls (a select's arrow, a dialog's close)
 * still draw theirs.
 *
 * Marks that are filled on purpose: the three dots of "more", the caret, and
 * the dot of "i" and "!".
 *
 * How a drawing becomes a component (and what `grid` means) is ./draw.ts.
 */

// A box with its lid on and a handle: a conversation put away (parity 10).
export const Archive = icon("Archive", [r(3.5, 4.5, 17, 4.5, 1), p("M5 9v9.5A1.5 1.5 0 0 0 6.5 20h11a1.5 1.5 0 0 0 1.5-1.5V9M10 13h4")]);
export const ChevronDown = icon("ChevronDown", [p("M6 9l6 6 6-6")]);
export const ChevronLeft = icon("ChevronLeft", [p("M15 6l-6 6 6 6")]);
export const ChevronRight = icon("ChevronRight", [p("M9 6l6 6-6 6")]);
export const ChevronUp = icon("ChevronUp", [p("M6 15l6-6 6 6")]);
export const Bell = icon("Bell", [p("M6 16.5V11a6 6 0 0 1 12 0v5.5l1.5 2h-15ZM10 20.5a2 2 0 0 0 4 0")]);
export const Brush = icon("Brush", [p("M19.5 4.5 11.8 12.2M14 10l-2-2M9.6 13.1c-2.1 0-3.6 1.5-3.6 3.6 0 1.4-.8 2.4-2 2.8 1 .7 2.4 1 3.6 1 2.6 0 4.6-2 4.6-4.6Z")]);
export const CaretRight = icon("CaretRight", [solid("M10 7.5l5.5 4.5-5.5 4.5Z")]);
export const ChatTyping = icon("ChatTyping", [p("M12 4.5c4.7 0 8.5 3.2 8.5 7.2s-3.8 7.3-8.5 7.3c-1.1 0-2.2-.2-3.2-.5L4.5 20l1.2-3.6a6.8 6.8 0 0 1-2.2-4.7C3.5 7.7 7.3 4.5 12 4.5Z"), dot(8.5, 11.8), dot(12, 11.8), dot(15.5, 11.8)]);
export const Chat = icon("Chat", [p("M12 4.5c4.7 0 8.5 3.2 8.5 7.2s-3.8 7.3-8.5 7.3c-1.1 0-2.2-.2-3.2-.5L4.5 20l1.2-3.6a6.8 6.8 0 0 1-2.2-4.7C3.5 7.7 7.3 4.5 12 4.5Z"), p("M8.5 10.5h7M8.5 13.5h4.5")]);
export const ChatSquare = icon("ChatSquare", [p("M4 5.5A1.5 1.5 0 0 1 5.5 4h13A1.5 1.5 0 0 1 20 5.5v10a1.5 1.5 0 0 1-1.5 1.5H9l-5 4ZM8 9h8M8 12.5h5")]);
// A speech bubble asking: a question on the side of the conversation (parity 4).
export const ChatQuestion = icon("ChatQuestion", [p("M12 4.5c4.7 0 8.5 3.2 8.5 7.2s-3.8 7.3-8.5 7.3c-1.1 0-2.2-.2-3.2-.5L4.5 20l1.2-3.6a6.8 6.8 0 0 1-2.2-4.7C3.5 7.7 7.3 4.5 12 4.5Z"), p("M10 10a2 2 0 1 1 2.9 1.8c-.6.3-.9.8-.9 1.4v.3"), dot(12, 15.6)]);
export const Check = icon("Check", [p("M5 12.5l4.5 4.5L19 7.5")]);
export const Clock = icon("Clock", [c(12, 12, 8.5), p("M12 7.5V12l3 2")]);
export const Close = icon("Close", [p("M6 6l12 12M18 6 6 18")]);
// The information library, at its root.
export const Book = icon("Book", [p("M5 5A1.5 1.5 0 0 1 6.5 3.5H19v14H6.5A1.5 1.5 0 0 0 5 19ZM5 19a1.5 1.5 0 0 0 1.5 1.5H19v-3M9 7.5h6")]);
export const Compass = icon("Compass", [c(12, 12, 8.5), p("M15.5 8.5 13.5 13.5 8.5 15.5 10.5 10.5Z")]);
export const Connection = icon("Connection", [p("M10 14a4 4 0 0 0 5.66 0l3-3a4 4 0 0 0-5.66-5.66l-1 1M14 10a4 4 0 0 0-5.66 0l-3 3a4 4 0 0 0 5.66 5.66l1-1")]);
export const Copy = icon("Copy", [r(9, 9, 11, 11, 1.5), p("M15 9V5.5A1.5 1.5 0 0 0 13.5 4h-8A1.5 1.5 0 0 0 4 5.5v8A1.5 1.5 0 0 0 5.5 15H9")]);
// A chip with its legs on two sides only: the old one's inner square and eight
// legs ran together into a cog at 14 pixels (2026-12-05).
export const Model = icon("Model", [r(6, 5.5, 12, 13, 2.5), p("M3 9.5h3M3 14.5h3M18 9.5h3M18 14.5h3")]);
export const Delete = icon("Delete", [p("M4 7h16M10 11v6M14 11v6M6 7l.9 12.6A1.5 1.5 0 0 0 8.4 21h7.2a1.5 1.5 0 0 0 1.5-1.4L18 7M9 7V4.5a.5.5 0 0 1 .5-.5h5a.5.5 0 0 1 .5.5V7")]);
export const Document = icon("Document", [p("M7 3h7l5 5v11.5a1.5 1.5 0 0 1-1.5 1.5h-10A1.5 1.5 0 0 1 5.5 19.5v-15A1.5 1.5 0 0 1 7 3ZM14 3v5h5"), p("M9 13h6M9 16.5h6")]);
export const DocumentChecked = icon("DocumentChecked", [p("M7 3h7l5 5v11.5a1.5 1.5 0 0 1-1.5 1.5h-10A1.5 1.5 0 0 1 5.5 19.5v-15A1.5 1.5 0 0 1 7 3ZM14 3v5h5"), p("M9 14.5l2 2 4-4")]);
export const DocumentCopy = icon("DocumentCopy", [r(4, 7, 12, 14, 1.5), p("M8 7V4.5A1.5 1.5 0 0 1 9.5 3H15l5 5v9.5a1.5 1.5 0 0 1-1.5 1.5H16M15 3v5h5")]);
export const Download = icon("Download", [p("M12 4v11M7 10l5 5 5-5M5 20h14")]);
export const Compose = icon("Compose", [p("M11 4.5H6A1.5 1.5 0 0 0 4.5 6v12A1.5 1.5 0 0 0 6 19.5h12a1.5 1.5 0 0 0 1.5-1.5v-5M9 15l.6-3.1 8.2-8.2a1.6 1.6 0 0 1 2.3 2.3l-8.2 8.2Z")]);
export const Edit = icon("Edit", [p("M4 20l1-4.5 11-11a2 2 0 0 1 2.8 0l.7.7a2 2 0 0 1 0 2.8l-11 11L4 20ZM14 6.5l3.5 3.5")]);
export const Expand = icon("Expand", [p("M4 6h16M4 12h9M4 18h16M16.5 9.5 19 12l-2.5 2.5")]);
export const Files = icon("Files", [p("M8.5 3.5H14l4 4v9.5a1 1 0 0 1-1 1H8.5a1 1 0 0 1-1-1v-12.5a1 1 0 0 1 1-1ZM14 3.5v4h4M4.5 7.5v12a1 1 0 0 0 1 1H14")]);
export const Fold = icon("Fold", [p("M4 6h16M11 12h9M4 18h16M7.5 9.5 5 12l2.5 2.5")]);
export const Folder = icon("Folder", [p("M3.5 7A1.5 1.5 0 0 1 5 5.5h4l2 2.5h8A1.5 1.5 0 0 1 20.5 9.5v8.5a1.5 1.5 0 0 1-1.5 1.5H5A1.5 1.5 0 0 1 3.5 18Z")]);
export const FolderAdd = icon("FolderAdd", [p("M3.5 7A1.5 1.5 0 0 1 5 5.5h4l2 2.5h8A1.5 1.5 0 0 1 20.5 9.5v8.5a1.5 1.5 0 0 1-1.5 1.5H5A1.5 1.5 0 0 1 3.5 18Z"), p("M12 11v5M9.5 13.5h5")]);
export const FolderOpened = icon("FolderOpened", [p("M4 19V6.5A1.5 1.5 0 0 1 5.5 5H9l2 2.5h6.5A1.5 1.5 0 0 1 19 9v1.5M4 19l2.6-7.2A1.5 1.5 0 0 1 8 10.8h12.6a.9.9 0 0 1 .85 1.2l-2.2 6a1.5 1.5 0 0 1-1.4 1H4Z")]);
export const FullScreen = icon("FullScreen", [p("M4 9V4h5M15 4h5v5M20 15v5h-5M9 20H4v-5")]);
export const Grid = icon("Grid", [r(4, 4, 6.5, 6.5, 1.5), r(13.5, 4, 6.5, 6.5, 1.5), r(4, 13.5, 6.5, 6.5, 1.5), r(13.5, 13.5, 6.5, 6.5, 1.5)]);
export const Home = icon("Home", [p("M4 10.5 12 4l8 6.5V19a1 1 0 0 1-1 1h-4.5v-5.5h-5V20H5a1 1 0 0 1-1-1Z")]);
// A tray with something in it: what waits on you (parity 10).
export const Inbox = icon("Inbox", [p("M4 13.5 6.5 5.5h11l2.5 8v4.5a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 18Z"), p("M4 13.5h4.5l1 2h5l1-2H20")]);
export const Info = icon("Info", [c(12, 12, 8.5), p("M12 11v5"), dot(12, 8)]);
export const Key = icon("Key", [c(8, 15, 4), p("M11 12l8-8M16 4h3v3M15.5 7.5l2 2")]);
// A shortcut (ui-details 47): the right panel's button and a shortcut's row when it has no icon of its own.
export const Lightning = icon("Lightning", [p("M13 3 5 13.5h6L10 21l8-10.5h-6Z")]);
export const Link = icon("Link", [p("M10 14a4 4 0 0 0 5.66 0l3-3a4 4 0 0 0-5.66-5.66l-1 1M14 10a4 4 0 0 0-5.66 0l-3 3a4 4 0 0 0 5.66 5.66l1-1")]);
export const List = icon("List", [p("M9 6h11M9 12h11M9 18h11M4.5 6h.5M4.5 12h.5M4.5 18h.5")]);
export const Loading = icon("Loading", [p("M12 3.5a8.5 8.5 0 1 0 8.5 8.5")]);
export const Lock = icon("Lock", [r(5, 10.5, 14, 10, 1.5), p("M8 10.5V8a4 4 0 0 1 8 0v2.5")]);
export const Wand = icon("Wand", [p("M5 19 15 9M13 7l4 4M18 3.5v3M16.5 5h3M20 10v2M19 11h2M10.5 3.5v2M9.5 4.5h2")]);
export const Monitor = icon("Monitor", [r(3, 4, 18, 12.5, 1.5), p("M8 20.5h8M12 16.5v4")]);
export const More = icon("More", [dot(6, 12), dot(12, 12), dot(18, 12)]);
export const Sliders = icon("Sliders", [p("M4 7h9M17 7h3M4 17h3M11 17h9"), c(15, 7, 2), c(9, 17, 2)]);
export const PieChart = icon("PieChart", [p("M11 4.06A8 8 0 1 0 19.94 13H11Z"), p("M14.5 3.6A7 7 0 0 1 20.4 9.5H14.5Z")]);
export const Plus = icon("Plus", [p("M12 5v14M5 12h14")]);
export const Refresh = icon("Refresh", [p("M20 12a8 8 0 1 1-2.34-5.66L20 8.5M20 3.5v5h-5")]);
/** Back to how it was: an arrow that turns back on itself (taking one file back to before a round). */
export const Undo = icon("Undo", [p("M9 14 4 9l5-5"), p("M4 9h10.5a5.5 5.5 0 0 1 0 11H11")]);
export const FitScreen = icon("FitScreen", [p("M9 4v5H4M20 9h-5V4M15 20v-5h5M4 15h5v5")]);
export const Search = icon("Search", [c(11, 11, 6.5), p("M16 16l4.5 4.5")]);
export const Setting = icon("Setting", [p("M10.92 5.49L10.87 3.47L13.13 3.47L13.08 5.49L15.84 6.63L17.23 5.17L18.83 6.77L17.37 8.16L18.51 10.92L20.53 10.87L20.53 13.13L18.51 13.08L17.37 15.84L18.83 17.23L17.23 18.83L15.84 17.37L13.08 18.51L13.13 20.53L10.87 20.53L10.92 18.51L8.16 17.37L6.77 18.83L5.17 17.23L6.63 15.84L5.49 13.08L3.47 13.13L3.47 10.87L5.49 10.92L6.63 8.16L5.17 6.77L6.77 5.17L8.16 6.63Z"), c(12, 12, 2.8)]);
export const Share = icon("Share", [c(18, 5.5, 2.5), c(6, 12, 2.5), c(18, 18.5, 2.5), p("M8.2 10.8l7.6-4.1M8.2 13.2l7.6 4.1")]);
export const SignOut = icon("SignOut", [p("M12 3.5v8M7.05 6.5a7.5 7.5 0 1 0 9.9 0")]);
// A command: a terminal window with its prompt. The same drawing as the work log's command step, the
// confirmation card's, a citation's and a source's (commandGlyph.test.ts holds the five together).
export const Terminal = icon("Terminal", [r(3, 4, 18, 16, 2.5), p("m7.5 9.5 2.5 2.5-2.5 2.5"), p("M12.5 14.5h4")]);
export const ToTop = icon("ToTop", [p("M5 4h14M12 20V8M7 13l5-5 5 5")]);
export const ArrowUpRight = icon("ArrowUpRight", [p("M7 17 17 7M8 7h9v9")]);
export const Upload = icon("Upload", [p("M12 15V4M7 9l5-5 5 5M5 20h14")]);
export const User = icon("User", [c(12, 8, 4), p("M4.5 20a7.5 7.5 0 0 1 15 0")]);
export const View = icon("View", [p("M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12Z"), c(12, 12, 3)]);
export const Warning = icon("Warning", [p("M12 4 2.8 19.5h18.4ZM12 10v4.5"), dot(12, 17)]);
export const WarningFilled = icon("WarningFilled", [c(12, 12, 8.5), p("M12 7.5v5"), dot(12, 16)]);

// ── Taken in on 2026-12-03 from the conversation page's own file, the Web
// services panel's and the configuration pages': one family, one file, and
// for each meaning one drawing (docs/design/icons, boards 03 and 04).

// The session sidebar, folded or unfolded: a window with its left column marked off.
export const Sidebar = icon("Sidebar", [r(3, 4, 18, 16, 2), p("M9 4v16")]);
// The phone-wide top bar's menu button (ui-details 13).
export const Menu = icon("Menu", [p("M4 7h16M4 12h16M4 17h16")]);
export const Send = icon("Send", [p("M12 19V5M5 12l7-7 7 7")]);
// Stop: a filled square, so that it is seen at once beside something that is running.
export const Stop = icon("Stop", [["rect", { x: 5, y: 5, width: 14, height: 14, rx: 3, fill: "currentColor", stroke: "none" }]]);
export const Play = icon("Play", [p("M8 5.5v13l10-6.5z")]);
export const Pause = icon("Pause", [r(6.5, 5, 3, 14, 0.8), r(14.5, 5, 3, 14, 0.8)]);
export const Microphone = icon("Microphone", [r(9, 3, 6, 11, 3), p("M5.5 10.5v.5a6.5 6.5 0 0 0 13 0v-.5M12 17.5V21M9 21h6")]);
export const MicrophoneOff = icon("MicrophoneOff", [p("M3 3l18 18M9.5 5a3 3 0 0 1 5.5 1v5M9 9v2a3 3 0 0 0 4.8 2.4M5.5 10.5v.5a6.5 6.5 0 0 0 10.7 5M18.5 10.5v.5a6.5 6.5 0 0 1-.6 2.7M12 17.5V21M9 21h6")]);
const speaker = p("M3 9h4l5-4v14l-5-4H3z");
export const Speaker = icon("Speaker", [speaker, p("M15.5 8.5a5 5 0 0 1 0 7M18 5.5a9 9 0 0 1 0 13")]);
export const SpeakerOff = icon("SpeakerOff", [speaker, p("M16 9.5l5 5m0-5-5 5")]);
// A shield: something stands between a request and its doing — ask for commands only, an Agent that
// waits for a yes. (Ask at every step is the Lock; the two had a lock each until 2026-12-03.)
export const Shield = icon("Shield", [p("M12 3l7 3v6c0 4.5-3 7.6-7 9-4-1.4-7-4.5-7-9V6z")]);
// Plan first: a sheet with its lines.
export const PlanFirst = icon("PlanFirst", [r(5, 4, 14, 17, 2), p("M9 9h6M9 13h6M9 17h3")]);
// Where the composer sits on the page.
export const ComposerLayout = icon("ComposerLayout", [r(9, 9, 6, 6, 1.5), p("M3 5h18M3 19h18M3 12h4m10 0h4")]);
// Web services: a rack of two, told apart from the browser panel's window and the globe.
export const Server = icon("Server", [r(3.5, 4, 17, 7, 2), r(3.5, 13, 17, 7, 2), p("M7.5 7.5h.01M7.5 16.5h.01M11 7.5h5M11 16.5h5")]);
// Something is put in: the arrow points up. Something is taken out: it points down.
export const Import = icon("Import", [p("M12 15V4M8 8l4-4 4 4"), p("M5 13v5a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2v-5")]);
// Opens the thing's own page, outside this one.
export const OpenExternal = icon("OpenExternal", [p("M14 5h5v5M19 5l-8 8"), p("M11 6H7a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h9a2 2 0 0 0 2-2v-4")]);
// A package, and what a build leaves behind.
export const Package = icon("Package", [p("M4 8h16v11a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1z"), p("M3 4h18v4H3z"), p("M10 12h4")]);
export const Fail = icon("Fail", [c(12, 12, 8.5), p("M9.5 9.5l5 5M14.5 9.5l-5 5")]);
// The same readings as a table (ui-details 58).
export const Table = icon("Table", [r(4, 5, 16, 14, 2), p("M4 10h16M10 10v9")]);
// Stays when its conversation is deleted.
export const Pin = icon("Pin", [p("M8 3.5h8M9.5 3.5v6L6.5 13.5h11l-3-4v-6M12 13.5v7")]);
// A remote address.
export const Globe = icon("Globe", [c(12, 12, 8), p("M4 12h16M12 4c2.5 2.6 2.5 13.4 0 16M12 4c-2.5 2.6-2.5 13.4 0 16")]);
// The right panel's two that were written where they are used: the browser-and-terminal window, a workflow.
export const AppWindow = icon("AppWindow", [r(3, 4, 18, 16, 2), p("M3 9h18M6.5 6.5h.01M9.5 6.5h.01")]);
export const Workflow = icon("Workflow", [r(3, 3, 7, 6, 1.5), r(14, 15, 7, 6, 1.5), p("M6.5 9v8a1 1 0 0 0 1 1H14m-2-3 3 3-3 3")]);

// ── Taken in on 2026-12-03 from the components that had each drawn its own: what the family did
// not have. A drawing made on a 20 or a 16 grid keeps its numbers and names its grid.
// A goal: what a run is working towards.
export const Target = icon("Target", [c(12, 12, 8.5), c(12, 12, 3.5)]);
// Work handed to several conversations at once.
export const Layers = icon("Layers", [p("M10 3 3 6.5 10 10l7-3.5z"), p("m3 10 7 3.5 7-3.5M3 13.5 10 17l7-3.5")], 20);
// Refer to this by name in the conversation.
export const At = icon("At", [c(12, 12, 3.5), p("M15.5 12v1.5a2.5 2.5 0 0 0 5 0V12a8.5 8.5 0 1 0-3.3 6.7")]);
// Code: a code step, the page's developer tools, an Agent made from code.
export const Code = icon("Code", [p("m8 5-6 7 6 7m8-14 6 7-6 7m-3-16-2 18")]);
// A skill: a box with its lid marked. The one drawing for it: the Studio rail, the slash menu, a
// command token, a step of the work log, the tile of a skill someone uploaded.
export const Skill = icon("Skill", [p("m12 3 9 5v8l-9 5-9-5V8l9-5Zm-9 5 9 5 9-5m-9 5v8M7.5 5.5l9 5")]);
// MCP: a plug, prongs up, on its cord. The one drawing for it: the Studio rail, the slash menu, a
// command token, a step of the work log. (A slanted pair of halves stood here; at 16 it read as an S.)
export const Plug = icon("Plug", [p("M9 3v5M15 3v5M6 8h12v3a6 6 0 0 1-12 0ZM12 17v5")]);
// What a turn changed.
export const Diff = icon("Diff", [r(3.5, 3.5, 17, 17, 3), p("M7.5 9h6m-3-3v6m2 4h4")]);
// An Agent at work for you: the assistant, a step of a workflow an Agent runs, a task handed to
// another Agent. (A person is UserCheck; the product's own Agents page keeps its speech bubble.)
export const Sparkles = icon("Sparkles", [p("M10 2.5l1.6 4.4 4.4 1.6-4.4 1.6L10 14.5l-1.6-4.4-4.4-1.6 4.4-1.6z"), p("M15.5 13.5l.6 1.6 1.6.6-1.6.6-.6 1.6-.6-1.6-1.6-.6 1.6-.6z")], 20);
// Nothing unsaved; checked.
export const ShieldCheck = icon("ShieldCheck", [p("M8 1.5 13 3v4c0 3-3 5.6-5 6.5C6 12.6 3 10 3 7V3l5-1.5Z"), p("m5.5 7.5 1.5 1.5 3.5-3.5")], 16);
// Lay the canvas out again.
export const Arrange = icon("Arrange", [r(2.5, 9, 6, 6, 1), r(15, 3, 6, 6, 1), r(15, 15, 6, 6, 1), p("M8.5 12H12M15 6h-3v12h3")]);
// Take the browser over by hand.
export const Mouse = icon("Mouse", [r(5, 2, 14, 20, 7), p("M12 6v4")]);
// Put the conversation away into a bar.
export const Minimize = icon("Minimize", [r(3, 3, 18, 18, 3), p("M3 17h18M12 6v7m-3-3 3 3 3-3")]);
// Waits for a person.
export const Hand = icon("Hand", [p("M5 7V3a1 1 0 0 1 2 0v4-5a1 1 0 0 1 2 0v5-4a1 1 0 0 1 2 0v5l1-1a1 1 0 0 1 2 1l-2 4a4 4 0 0 1-7 0L2 8a1 1 0 0 1 2-1l1 1")], 16);
// The small map of a canvas.
export const MiniMap = icon("MiniMap", [r(3, 4, 18, 16, 2), p("M11 12h7v5h-7z")]);
// A step done once for each item.
export const Iteration = icon("Iteration", [p("M4 5h12l4 4-4 4M20 19H8l-4-4 4-4M4 5v4M20 19v-4")]);
// Do again what was undone.
export const Redo = icon("Redo", [p("m13 4 4 4-4 4M17 8H9a6 6 0 0 0-6 6v2")], 20);
// Back, in a browser's history.
export const Back = icon("Back", [p("M16 10H4m5-5-5 5 5 5")], 20);
// Forward; becomes; goes to.
export const Forward = icon("Forward", [p("M5 12h14M13 6l6 6-6 6")]);
// Steps that run side by side.
export const Branch = icon("Branch", [p("M3 12h7V5h10M10 12v7h10M17 2l3 3-3 3M17 16l3 3-3 3")]);
// Branches come back together.
export const Join = icon("Join", [p("M3 5h7v14H3M10 12h11M18 9l3 3-3 3")]);
// What a workflow is given to start.
export const Input = icon("Input", [p("M4 12h12m-5-5 5 5-5 5M17 4h3v16h-3")]);
// A step that chooses the way on.
export const Decision = icon("Decision", [p("m12 2 10 10-10 10L2 12zM9 9a3 3 0 1 1 4 3v2M12 17h.01")]);
// A person confirms.
export const UserCheck = icon("UserCheck", [c(12, 8, 3), p("M5 20v-2a7 7 0 0 1 14 0v2M9 15l3 3 5-5")]);
// Wrap long lines.
export const WrapLines = icon("WrapLines", [p("M3 4h14M3 8.5h10.5a3 3 0 0 1 0 6h-3m2.25-2.25L10.5 14.5l2.25 2.25M3 14.5h3")], 20);
// Pick something on the page.
export const Pick = icon("Pick", [p("M4 3v6m-3-3h6m1 3 4 12 3-6 6-3-13-3Z")]);
// A tool call that is none of the kinds with a mark of their own: a wrench, the one a content
// block draws (blocks/blockGlyphs.ts). (What stood here had one jaw and read as a pen.)
export const Tool = icon("Tool", [p("M14.5 6.5a4 4 0 0 0-5.3 5.3L4 17l3 3 5.2-5.2a4 4 0 0 0 5.3-5.3L15 12l-3-3z")]);

// ── Drawn on 2026-12-04 for the marks an Agent can be given (agentIcons.ts): the
// meanings the family did not have yet. Each sits on one of the four base shapes
// of board 02 — landscape 18×14, portrait 14×18, square 16, circle 18 — with at
// least three units between two lines and no more than three parts.
// Mail: an envelope and its flap.
export const Mail = icon("Mail", [r(3, 5, 18, 14, 2), p("M4 7.5l8 5.5 8-5.5")]);
// A day planned: a page of a calendar, its two rings and its heading.
export const Calendar = icon("Calendar", [r(4, 5, 16, 15, 2), p("M8.5 3v4M15.5 3v4M4 10h16")]);
// From one language to another: a character, and a letter.
export const Translate = icon("Translate", [p("M3 6h10M8 3.5V6M5.5 6c.9 3.3 3.2 6 6.5 7.5M10.5 6c-.8 3.6-3 6.3-7 8"), p("M13 20.5l4-9.5 4 9.5M14.6 17h4.8")]);
// Stored records: a drum of data with one band.
export const Database = icon("Database", [p("M19 6.5c0 1.66-3.13 3-7 3s-7-1.34-7-3 3.13-3 7-3 7 1.34 7 3Z"), p("M5 6.5v11c0 1.66 3.13 3 7 3s7-1.34 7-3v-11"), p("M5 12c0 1.66 3.13 3 7 3s7-1.34 7-3")]);
// Things and how they are linked: three nodes, each joined to the other two.
// (Share is two lines from one node; this one is closed.)
export const Network = icon("Network", [c(12, 5.5, 2.5), c(5.5, 17.5, 2.5), c(18.5, 17.5, 2.5), p("M10.8 7.7 6.7 15.3M13.2 7.7l4.1 7.6M8 17.5h8")]);
// A flaw to be found: a beetle, its head, its legs.
export const Bug = icon("Bug", [p("M9 9V8.5a3 3 0 0 1 6 0V9"), r(7.5, 9, 9, 11.5, 4.5), p("M7.5 13H4M20 13h-3.5M7.5 17.5 4.5 19M16.5 17.5l3 1.5M8.5 10 5.5 8M15.5 10l3-2")]);
// A picture: a frame, a hill and the sun. (Not "Image": that name is the page's own constructor.)
export const Picture = icon("Picture", [r(3, 5, 18, 14, 2), c(15.5, 9.5, 1.5), p("M3.5 17 9 11.5l4.5 4.5 2.5-2.5 4.5 4.5")]);
// Music: two notes under one beam.
export const Music = icon("Music", [p("M9 17V6.5l10-2V15"), c(6.5, 17, 2.5), c(16.5, 15, 2.5)]);
// Video: a camera body and its lens.
export const Video = icon("Video", [r(3, 6, 12.5, 12, 2), p("M15.5 10.5 21 7.5v9l-5.5-3")]);
// Places and the way between them: a map folded in three. (Not "Map": that is the language's own.)
export const Places = icon("Places", [p("M3.5 6.5 9 4.5l6 2 5.5-2v13l-5.5 2-6-2-5.5 2Z"), p("M9 4.5v13M15 6.5v13")]);
// Money: a banknote, its middle and a mark at each end.
export const Money = icon("Money", [r(3, 6, 18, 12, 2), c(12, 12, 2.5), p("M6.5 12h.01M17.5 12h.01")]);
// Buying: a cart on its wheels.
export const Shopping = icon("Shopping", [p("M3 4.5h2.5l2 9.5h11l2-7H6.4"), c(9, 19, 1.5), c(17, 19, 1.5)]);
// Care: a heart.
export const Care = icon("Care", [p("M12 20s-7.5-4.4-7.5-10a4.3 4.3 0 0 1 7.5-2.9 4.3 4.3 0 0 1 7.5 2.9c0 5.6-7.5 10-7.5 10Z")]);
// Trying things out: a flask with something in it.
export const Lab = icon("Lab", [p("M9.5 3.5h5"), p("M10.5 3.5v5.2L5.2 18.3a1.5 1.5 0 0 0 1.3 2.2h11a1.5 1.5 0 0 0 1.3-2.2L13.5 8.7V3.5"), p("M7.5 15h9")]);

/**
 * The names these icons had before 2026-12-03: Element Plus's, which say what
 * is drawn (a magic stick, a document being copied) rather than what it means
 * here. Nothing in this tree uses them (icons/names.test.ts); they are kept so
 * that a branch written before the change still builds when it is merged.
 * One old name is not here because it is now another icon's: Edit was the
 * square with a pencil (now Compose) and is the pencil (was EditPen).
 *
 * @deprecated Use the name on the left.
 */
export {
  Home as House,
  Home as HomeFilled,
  Sliders as Operation,
  More as MoreFilled,
  FitScreen as ScaleToOriginal,
  ChevronLeft as ArrowLeft,
  ChevronRight as ArrowRight,
  ChevronDown as ArrowDown,
  ChevronUp as ArrowUp,
  ToTop as Top,
  ArrowUpRight as TopRight,
  Edit as EditPen,
  Copy as CopyDocument,
  Undo as RefreshLeft,
  SignOut as SwitchButton,
  Book as Collection,
  Model as Cpu,
  Chat as ChatLineRound,
  ChatTyping as ChatDotRound,
  ChatSquare as ChatLineSquare,
  Info as InfoFilled,
  Wand as MagicStick,
  // A second box, drawn without the mark on its lid, stood for an uploaded skill.
  Skill as Box,
  // The Web services panel's own arrow down to a line, one unit off the family's.
  Download as Export,
};
