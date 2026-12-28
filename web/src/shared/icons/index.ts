import {
  Activity01Icon,
  Add01Icon,
  AlertCircleIcon,
  ArrowDown01Icon,
  ArrowLeft01Icon,
  ArrowLeft02Icon,
  ArrowRight01Icon,
  ArrowRight02Icon,
  ArrowUp01Icon,
  ArrowUp02Icon,
  ArrowUpRight01Icon,
  BendToolIcon,
  Bookmark02Icon,
  BookOpenTextIcon,
  BubbleChatQuestionIcon,
  BulbChargingIcon,
  Camera01Icon,
  Cancel01Icon,
  CancelCircleIcon,
  ChartHistogramIcon,
  CloudDownloadIcon,
  CloudUploadIcon,
  Coffee02Icon,
  ComputerIcon,
  ComputerTerminal01Icon,
  Copy01Icon,
  DatabaseIcon,
  Delete02Icon,
  Download01Icon,
  Download04Icon,
  DragDropVerticalIcon,
  File01Icon,
  File02Icon,
  FileAddIcon,
  FileAudioIcon,
  FileBracesIcon,
  FileSpreadsheetIcon,
  FileTerminalIcon,
  FileUnknownIcon,
  FileVideoIcon,
  FileZipIcon,
  FlashIcon,
  Folder01Icon,
  FolderAddIcon,
  FolderOpenIcon,
  FolderSearchIcon,
  FolderTreeIcon,
  FolderUploadIcon,
  FootprintsIcon,
  GitBranchIcon,
  GitCommitHorizontalIcon,
  GitForkIcon,
  Globe02Icon,
  Home03Icon,
  Image01Icon,
  ImageAdd01Icon,
  InformationCircleIcon,
  KeyboardIcon,
  LaptopIcon,
  Layers01Icon,
  Link01Icon,
  LightbulbOffIcon,
  LayoutListIcon,
  ListViewIcon,
  Loading03Icon,
  Logout01Icon,
  MapsLocation01Icon,
  Menu01Icon,
  Moon02Icon,
  MoreVerticalIcon,
  NotificationSquareIcon,
  PackageIcon,
  PaintBoardIcon,
  PaperclipIcon,
  PencilEdit01Icon,
  PencilEdit02Icon,
  PinIcon,
  PinOffIcon,
  PlayIcon,
  Presentation01Icon,
  ReloadIcon,
  Remove01Icon,
  ScanIcon,
  SecurityCheckIcon,
  ShieldQuestionMarkIcon,
  ShieldXIcon,
  Search01Icon,
  Settings04Icon,
  Share08Icon,
  SidebarBottomIcon,
  SidebarLeftIcon,
  SidebarRightIcon,
  SlidersHorizontalIcon,
  SourceCodeIcon,
  SquareLock02Icon,
  StopIcon,
  StopWatchIcon,
  Sun03Icon,
  Task01Icon,
  TerminalIcon,
  TextSelectIcon,
  TextWrapIcon,
  Tick02Icon,
  Unlink01Icon,
  Upload01Icon,
  UserIcon,
  ViewIcon,
  ViewOffIcon,
  WifiDisconnected04Icon,
  WorkflowSquare01Icon,
} from '@hugeicons/core-free-icons'
import { createHugeIcon } from './createHugeIcon'
import {
  cloudOutline,
  cloudFilled,
  serverOutline,
  serverFilled,
  settingsOutline,
  settingsFilled,
} from './navigationArtwork'

export { default as AnimatedCheck } from './AnimatedCheckIcon.vue'
export { default as CheckSquare } from './CheckSquareIcon.vue'
export { default as MessageCircle, default as MessageSquare } from './ConversationIcon.vue'
export { default as Send } from './SendIcon.vue'

export const Activity = createHugeIcon('activity', Activity01Icon)
export const AlertCircle = createHugeIcon('alert-circle', AlertCircleIcon)
export const ArrowDownToLine = createHugeIcon('arrow-down-to-line', Download01Icon)
export const ArrowLeft = createHugeIcon('arrow-left', ArrowLeft02Icon)
export const ArrowRight = createHugeIcon('arrow-right', ArrowRight02Icon)
export const ArrowUp = createHugeIcon('arrow-up', ArrowUp02Icon)
export const ArrowUpRight = createHugeIcon('arrow-up-right', ArrowUpRight01Icon)
export const BarChart3 = createHugeIcon('bar-chart3', ChartHistogramIcon)
export const BookOpenText = createHugeIcon('book-open-text', BookOpenTextIcon)
export const Bookmark = createHugeIcon('bookmark', Bookmark02Icon)
export const Boxes = createHugeIcon('boxes', PackageIcon)
// 基于 WorkflowCircle06Icon 去掉顶环并向上延伸主干：24px 全画布跨度（x=6..18）配合 R=6 圆角弯头与水平直臂，两枚 r=2.5 端环舒展分离。
export const BranchFork = createHugeIcon('branch-fork', [
  [
    'circle',
    { cx: '6', cy: '18.75', r: '2.5', stroke: 'currentColor', strokeWidth: '1.5', key: '0' },
  ],
  [
    'circle',
    { cx: '18', cy: '13', r: '2.5', stroke: 'currentColor', strokeWidth: '1.5', key: '1' },
  ],
  [
    'path',
    {
      d: 'M6 2.75V16.25',
      stroke: 'currentColor',
      strokeWidth: '1.5',
      strokeLinecap: 'round',
      strokeLinejoin: 'round',
      key: '2',
    },
  ],
  [
    'path',
    {
      d: 'M6 7C6 10.3137 8.68629 13 12 13H15.5',
      stroke: 'currentColor',
      strokeWidth: '1.5',
      strokeLinecap: 'round',
      strokeLinejoin: 'round',
      key: '3',
    },
  ],
])
export const Camera = createHugeIcon('camera', Camera01Icon)
export const Check = createHugeIcon('check', Tick02Icon)
export const ChevronDown = createHugeIcon('chevron-down', ArrowDown01Icon)
export const ChevronLeft = createHugeIcon('chevron-left', ArrowLeft01Icon)
export const ChevronRight = createHugeIcon('chevron-right', ArrowRight01Icon)
export const ChevronUp = createHugeIcon('chevron-up', ArrowUp01Icon)
export const Cloud = createHugeIcon('cloud', cloudOutline, cloudFilled)
export const CloudDownload = createHugeIcon('cloud-download', CloudDownloadIcon)
export const CloudUpload = createHugeIcon('cloud-upload', CloudUploadIcon)
export const Code2 = createHugeIcon('code2', SourceCodeIcon)
export const Coffee = createHugeIcon('coffee', Coffee02Icon)
export const Copy = createHugeIcon('copy', Copy01Icon)
export const Database = createHugeIcon('database', DatabaseIcon)
export const Download = createHugeIcon('download', Download04Icon)
export const Eye = createHugeIcon('eye', ViewIcon)
export const EyeOff = createHugeIcon('eye-off', ViewOffIcon)
export const File = createHugeIcon('file', File01Icon)
export const FileAudio = createHugeIcon('file-audio', FileAudioIcon)
export const FileBraces = createHugeIcon('file-braces', FileBracesIcon)
export const FilePlus2 = createHugeIcon('file-plus2', FileAddIcon)
export const FileQuestion = createHugeIcon('file-question', FileUnknownIcon)
export const FileSpreadsheet = createHugeIcon('file-spreadsheet', FileSpreadsheetIcon)
export const FileTerminal = createHugeIcon('file-terminal', FileTerminalIcon)
export const FileText = createHugeIcon('file-text', File02Icon)
export const FileVideo = createHugeIcon('file-video', FileVideoIcon)
export const FileZip = createHugeIcon('file-zip', FileZipIcon)
export const Folder = createHugeIcon('folder', Folder01Icon)
export const FolderOpen = createHugeIcon('folder-open', FolderOpenIcon)
export const FolderPlus = createHugeIcon('folder-plus', FolderAddIcon)
export const FolderSearch = createHugeIcon('folder-search', FolderSearchIcon)
export const FolderTree = createHugeIcon('folder-tree', FolderTreeIcon)
export const FolderUp = createHugeIcon('folder-up', FolderUploadIcon)
// 原图前两条路径是左脚，后两条是右脚。鞋底和鞋跟一起错开，缩小时仍能看出步幅。
export const Footprints = createHugeIcon(
  'footprints',
  FootprintsIcon.map(
    ([tag, attrs], i) =>
      [
        tag,
        {
          ...attrs,
          fill: 'currentColor',
          transform: i < 2 ? 'translate(0 1.5)' : 'translate(0 -1.5)',
        },
      ] as const
  )
)
export const GitBranch = createHugeIcon('git-branch', GitBranchIcon)
export const GitCommitHorizontal = createHugeIcon('git-commit-horizontal', GitCommitHorizontalIcon)
export const GitFork = createHugeIcon('git-fork', GitForkIcon)
export const Globe = createHugeIcon('globe', Globe02Icon)
export const Globe2 = createHugeIcon('globe2', Globe02Icon)
export const GripVertical = createHugeIcon('grip-vertical', DragDropVerticalIcon)
export const Home = createHugeIcon('home', Home03Icon)
export const Image = createHugeIcon('image', Image01Icon)
export const ImagePlus = createHugeIcon('image-plus', ImageAdd01Icon)
export const Info = createHugeIcon('info', InformationCircleIcon)
export const Keyboard = createHugeIcon('keyboard', KeyboardIcon)
export const Laptop = createHugeIcon('laptop', LaptopIcon)
export const Layers = createHugeIcon('layers', Layers01Icon)
export const Link = createHugeIcon('link', Link01Icon)
export const Lightbulb = createHugeIcon('bulb-charging', BulbChargingIcon)
export const LightbulbOff = createHugeIcon('lightbulb-off', LightbulbOffIcon)
/**
 * Auto thinking: the native bulb-charging, full size, with a drawn A in its lower-right
 * negative space. The A shares the 1.5 stroke, round joins and y=22 baseline; its
 * crossbar meets both legs and stays clear of the bulb's open neck and base.
 */
export const LightbulbAuto = createHugeIcon('bulb-charging-auto', [
  ...BulbChargingIcon,
  [
    'path',
    {
      d: 'M17.75 22L20 16.5L22.25 22M18.5682 20H21.4318',
      stroke: 'currentColor',
      strokeWidth: '1.5',
      strokeLinecap: 'round',
      strokeLinejoin: 'round',
      key: 'auto-a',
    },
  ],
])
export const ListChecks = createHugeIcon('list-checks', Task01Icon)
export const LayoutList = createHugeIcon('layout-list', LayoutListIcon)
export const ListEnd = createHugeIcon('list-end', ListViewIcon)
export const Loader2 = createHugeIcon('loader2', Loading03Icon)
export const Lock = createHugeIcon('lock', SquareLock02Icon)
export const LogOut = createHugeIcon('log-out', Logout01Icon)
export const MapPinned = createHugeIcon('map-pinned', MapsLocation01Icon)
export const Menu = createHugeIcon('menu', Menu01Icon)
export const Minus = createHugeIcon('minus', Remove01Icon)
export const Monitor = createHugeIcon('monitor', ComputerIcon)
export const Moon = createHugeIcon('moon', Moon02Icon)
export const MoreVertical = createHugeIcon('more-vertical', MoreVerticalIcon)
export const Palette = createHugeIcon('palette', PaintBoardIcon)
export const PanelBottom = createHugeIcon('panel-bottom', SidebarBottomIcon)
export const PanelLeft = createHugeIcon('panel-left', SidebarLeftIcon)
export const PanelRight = createHugeIcon('panel-right', SidebarRightIcon)
export const Paperclip = createHugeIcon('paperclip', PaperclipIcon)
export const Pencil = createHugeIcon('pencil', PencilEdit02Icon)
export const PencilLine = createHugeIcon('pencil-line', PencilEdit01Icon)
export const Pin = createHugeIcon('pin', PinIcon)
export const PinOff = createHugeIcon('pin-off', PinOffIcon)
export const Play = createHugeIcon('play', PlayIcon)
export const Plus = createHugeIcon('plus', Add01Icon)
export const Presentation = createHugeIcon('presentation', Presentation01Icon)
// 几何斜切实心上引号：无空心环结构、24px 画布居中，在 12–16px 仍清晰利落。
export const Quote = createHugeIcon('quote', [
  [
    'path',
    {
      d: 'M7.55 6.5H9.45C9.95 6.5 10.25 7.02 10.02 7.47L7.95 11.8H9.2C9.92 11.8 10.5 12.38 10.5 13.1V16.2C10.5 16.92 9.92 17.5 9.2 17.5H5.8C5.08 17.5 4.5 16.92 4.5 16.2V12.85C4.5 12.42 4.62 12.0 4.84 11.62L6.98 6.88C7.09 6.65 7.31 6.5 7.55 6.5Z',
      fill: 'currentColor',
      stroke: 'none',
      key: '0',
    },
  ],
  [
    'path',
    {
      d: 'M16.55 6.5H18.45C18.95 6.5 19.25 7.02 19.02 7.47L16.95 11.8H18.2C18.92 11.8 19.5 12.38 19.5 13.1V16.2C19.5 16.92 18.92 17.5 18.2 17.5H14.8C14.08 17.5 13.5 16.92 13.5 16.2V12.85C13.5 12.42 13.62 12.0 13.84 11.62L15.98 6.88C16.09 6.65 16.31 6.5 16.55 6.5Z',
      fill: 'currentColor',
      stroke: 'none',
      key: '1',
    },
  ],
])
export const RefreshCw = createHugeIcon('refresh-cw', ReloadIcon)
export const RotateCcw = createHugeIcon('rotate-ccw', ReloadIcon)
export const RotateCw = createHugeIcon('rotate-cw', ReloadIcon)
export const Scan = createHugeIcon('scan', ScanIcon)
export const Search = createHugeIcon('search', Search01Icon)
export const Server = createHugeIcon('server', serverOutline, serverFilled)
export const Settings = createHugeIcon('settings', settingsOutline, settingsFilled)
export const Settings2 = createHugeIcon('settings2', Settings04Icon)
export const Share2 = createHugeIcon('share2', Share08Icon)
export const ShieldCheck = createHugeIcon('shield-check', SecurityCheckIcon)
// One shield outline (ShieldCheck's) across states; only the mark inside changes.
export const ShieldQuestion = createHugeIcon('shield-question', ShieldQuestionMarkIcon)
export const ShieldX = createHugeIcon('shield-x', [
  ...SecurityCheckIcon.slice(0, 1),
  ...ShieldXIcon.slice(1),
])
export const SlidersHorizontal = createHugeIcon('sliders-horizontal', SlidersHorizontalIcon)
export const Spline = createHugeIcon('spline', BendToolIcon)
export const Square = createHugeIcon('square', StopIcon)
export const SquareUnread = createHugeIcon('square-unread', [
  ...NotificationSquareIcon.slice(0, 1),
  ['circle', { cx: 18, cy: 6, r: 3.5, fill: 'currentColor', stroke: 'none' }],
])
export const SquareTerminal = createHugeIcon('square-terminal', ComputerTerminal01Icon)
export const Sun = createHugeIcon('sun', Sun03Icon)
export const Terminal = createHugeIcon('terminal', TerminalIcon)
export const TerminalSquare = createHugeIcon('terminal-square', ComputerTerminal01Icon)
export const TextSelect = createHugeIcon('text-select', TextSelectIcon)
export const TextWrap = createHugeIcon('text-wrap', TextWrapIcon)
export const MessageQuestion = createHugeIcon('message-question', BubbleChatQuestionIcon)
export const Timer = createHugeIcon('timer', StopWatchIcon)
export const Trash2 = createHugeIcon('trash2', Delete02Icon)
export const Unlink = createHugeIcon('unlink', Unlink01Icon)
export const Upload = createHugeIcon('upload', Upload01Icon)
export const User = createHugeIcon('user', UserIcon)
export const WifiOff = createHugeIcon('wifi-off', WifiDisconnected04Icon)
export const Workflow = createHugeIcon('workflow', WorkflowSquare01Icon)
export const X = createHugeIcon('x', Cancel01Icon)
export const XCircle = createHugeIcon('x-circle', CancelCircleIcon)
export const Zap = createHugeIcon('zap', FlashIcon)
