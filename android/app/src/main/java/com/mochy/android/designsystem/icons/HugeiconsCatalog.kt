package com.mochy.android.designsystem.icons

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathFillType
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Fill
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.svg.SvgBounds
import com.mochy.android.designsystem.svg.SvgPathParser
import java.util.concurrent.ConcurrentHashMap
import kotlin.math.min

/**
 * Exhaustive 114-entry Mochy vector icon catalog matching `web/src/shared/icons/index.ts`
 * and `web/src/shared/icons/navigationArtwork.ts`.
 */
enum class MochyIconName {
    Activity,
    AlertCircle,
    ArrowDownToLine,
    ArrowLeft,
    ArrowRight,
    ArrowUp,
    ArrowUpRight,
    BarChart3,
    BookOpenText,
    Bookmark,
    Boxes,
    Camera,
    Check,
    CheckSquare,
    ChevronDown,
    ChevronLeft,
    ChevronRight,
    ChevronUp,
    Cloud,
    CloudDownload,
    CloudUpload,
    Code2,
    Coffee,
    Copy,
    Database,
    Download,
    Eye,
    EyeOff,
    File,
    FilePlus2,
    FileQuestion,
    FileText,
    Folder,
    FolderOpen,
    FolderPlus,
    FolderSearch,
    FolderTree,
    FolderUp,
    Footprints,
    GitBranch,
    GitCommitHorizontal,
    GitFork,
    Globe,
    Globe2,
    GripVertical,
    Home,
    Image,
    ImagePlus,
    Info,
    Keyboard,
    Laptop,
    Layers,
    LayoutList,
    Lightbulb,
    LightbulbAuto,
    LightbulbOff,
    Link,
    ListChecks,
    ListEnd,
    Loader2,
    Lock,
    LogOut,
    MapPinned,
    Menu,
    MessageQuestion,
    MessageSquare,
    Minus,
    Monitor,
    Moon,
    MoreVertical,
    Palette,
    PanelBottom,
    PanelLeft,
    PanelRight,
    Pencil,
    PencilLine,
    Pin,
    PinOff,
    Play,
    Plus,
    Quote,
    RefreshCw,
    RotateCcw,
    RotateCw,
    Scan,
    Search,
    Send,
    Server,
    Settings,
    Settings2,
    Share2,
    ShieldCheck,
    ShieldQuestion,
    ShieldX,
    SlidersHorizontal,
    Spline,
    Square,
    SquareTerminal,
    SquareUnread,
    Sun,
    Terminal,
    TerminalSquare,
    TextSelect,
    TextWrap,
    Timer,
    Trash2,
    Unlink,
    Upload,
    User,
    WifiOff,
    Workflow,
    X,
    XCircle,
    Zap,
}

sealed interface HugeiconGeometry {
    data class SvgPath(val d: String) : HugeiconGeometry
    data class Circle(val cx: Float, val cy: Float, val r: Float) : HugeiconGeometry
    data class Ellipse(val cx: Float, val cy: Float, val rx: Float, val ry: Float) : HugeiconGeometry
}

data class HugeiconPrimitive(
    val geometry: HugeiconGeometry,
    val fill: Boolean = false,
    val eoFill: Boolean = false,
    val stroke: Boolean = true,
    val tx: Float = 0f,
    val ty: Float = 0f,
    val scale: Float = 1f,
) {
    fun computeBounds(): SvgBounds? {
        val raw = when (val g = geometry) {
            is HugeiconGeometry.SvgPath -> SvgPathParser.computeBounds(SvgPathParser.parseSegments(g.d))
            is HugeiconGeometry.Circle -> SvgBounds(g.cx - g.r, g.cy - g.r, g.cx + g.r, g.cy + g.r)
            is HugeiconGeometry.Ellipse -> SvgBounds(g.cx - g.rx, g.cy - g.ry, g.cx + g.rx, g.cy + g.ry)
        } ?: return null

        fun txCoord(x: Float): Float = if (scale != 1f) (x - 12f) * scale + 12f + tx else x + tx
        fun tyCoord(y: Float): Float = if (scale != 1f) (y - 12f) * scale + 12f + ty else y + ty
        return SvgBounds(
            minX = txCoord(raw.minX),
            minY = tyCoord(raw.minY),
            maxX = txCoord(raw.maxX),
            maxY = tyCoord(raw.maxY),
        )
    }

    companion object {
        fun path(
            d: String,
            fill: Boolean = false,
            eoFill: Boolean = false,
            stroke: Boolean = true,
            tx: Float = 0f,
            ty: Float = 0f,
            scale: Float = 1f,
        ): HugeiconPrimitive = HugeiconPrimitive(
            geometry = HugeiconGeometry.SvgPath(d),
            fill = fill,
            eoFill = eoFill,
            stroke = stroke,
            tx = tx,
            ty = ty,
            scale = scale,
        )

        fun circle(
            cx: Float,
            cy: Float,
            r: Float,
            fill: Boolean = false,
            eoFill: Boolean = false,
            stroke: Boolean = true,
            tx: Float = 0f,
            ty: Float = 0f,
            scale: Float = 1f,
        ): HugeiconPrimitive = HugeiconPrimitive(
            geometry = HugeiconGeometry.Circle(cx, cy, r),
            fill = fill,
            eoFill = eoFill,
            stroke = stroke,
            tx = tx,
            ty = ty,
            scale = scale,
        )

        fun ellipse(
            cx: Float,
            cy: Float,
            rx: Float,
            ry: Float,
            fill: Boolean = false,
            eoFill: Boolean = false,
            stroke: Boolean = true,
            tx: Float = 0f,
            ty: Float = 0f,
            scale: Float = 1f,
        ): HugeiconPrimitive = HugeiconPrimitive(
            geometry = HugeiconGeometry.Ellipse(cx, cy, rx, ry),
            fill = fill,
            eoFill = eoFill,
            stroke = stroke,
            tx = tx,
            ty = ty,
            scale = scale,
        )
    }
}

object HugeiconsCatalog {
    private val ellipsePathCache = ConcurrentHashMap<HugeiconGeometry, Path>()

    fun primitives(name: MochyIconName, filled: Boolean = false): List<HugeiconPrimitive> {
        if (filled) {
            HugeiconsPathsA.filledPrimitives(name)?.let { return it }
        }
        return HugeiconsPathsA.primitives(name)
            ?: HugeiconsPathsB.primitives(name)
            ?: HugeiconsPathsC.primitives(name)
            ?: HugeiconsPathsD.primitives(name)
            ?: emptyList()
    }

    internal fun composePathFor(primitive: HugeiconPrimitive): Path {
        val fillType = if (primitive.eoFill) PathFillType.EvenOdd else PathFillType.NonZero
        return when (val g = primitive.geometry) {
            is HugeiconGeometry.SvgPath -> SvgPathParser.toComposePath(g.d, fillType)
            is HugeiconGeometry.Circle -> ellipsePathCache.getOrPut(g) {
                Path().apply { addOval(Rect(g.cx - g.r, g.cy - g.r, g.cx + g.r, g.cy + g.r)) }
            }
            is HugeiconGeometry.Ellipse -> ellipsePathCache.getOrPut(g) {
                Path().apply { addOval(Rect(g.cx - g.rx, g.cy - g.ry, g.cx + g.rx, g.cy + g.ry)) }
            }
        }
    }
}

/**
 * Renders any of Mochy's 114 Hugeicons / MingCute / Phosphor vector icons on a normalized
 * `24x24` coordinate frame with rounded caps and joins (`1.5.dp` baseline stroke).
 */
@Composable
fun MochyHugeicon(
    name: MochyIconName,
    tint: Color,
    modifier: Modifier = Modifier,
    size: Dp = 18.dp,
    strokeWidth: Dp = 1.5.dp,
    filled: Boolean = false,
    contentDescription: String? = null,
) {
    val primitives = HugeiconsCatalog.primitives(name, filled)
    val semanticsModifier = if (contentDescription == null) {
        Modifier.clearAndSetSemantics {}
    } else {
        Modifier.semantics { this.contentDescription = contentDescription }
    }

    Canvas(
        modifier = modifier
            .size(size)
            .then(semanticsModifier),
    ) {
        val viewBoxStroke = (strokeWidth.toPx() / 24.dp.toPx()) * 24f
        drawHugeiconPrimitives(primitives, tint, viewBoxStroke)
    }
}

internal fun DrawScope.drawHugeiconPrimitives(
    primitives: List<HugeiconPrimitive>,
    tint: Color,
    viewBoxStrokeWidth: Float,
) {
    val minDim = min(size.width, size.height)
    if (minDim <= 0f) return
    val s = minDim / 24f
    val dx = (size.width - 24f * s) * 0.5f
    val dy = (size.height - 24f * s) * 0.5f
    val strokeStyle = Stroke(
        width = viewBoxStrokeWidth,
        cap = StrokeCap.Round,
        join = StrokeJoin.Round,
    )

    withTransform({
        translate(left = dx, top = dy)
        scale(scaleX = s, scaleY = s, pivot = Offset.Zero)
    }) {
        for (prim in primitives) {
            val path = HugeiconsCatalog.composePathFor(prim)
            val hasTransform = prim.tx != 0f || prim.ty != 0f || prim.scale != 1f
            if (hasTransform) {
                withTransform({
                    if (prim.scale != 1f) {
                        translate(left = 12f + prim.tx, top = 12f + prim.ty)
                        scale(scaleX = prim.scale, scaleY = prim.scale, pivot = Offset.Zero)
                        translate(left = -12f, top = -12f)
                    } else {
                        translate(left = prim.tx, top = prim.ty)
                    }
                }) {
                    if (prim.fill) drawPath(path = path, color = tint, style = Fill)
                    if (prim.stroke) drawPath(path = path, color = tint, style = strokeStyle)
                }
            } else {
                if (prim.fill) drawPath(path = path, color = tint, style = Fill)
                if (prim.stroke) drawPath(path = path, color = tint, style = strokeStyle)
            }
        }
    }
}
