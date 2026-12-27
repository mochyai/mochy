package com.mochy.android.features.cloudspace

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.CloudSpaceEntry

/**
 * Compact-width quick-jump folder-tree sheet replacing the vertical stacked master tree above
 * the phone file list (`docs/mobile-design-system.md` §2).
 */
@Composable
internal fun CloudSpaceQuickJumpSheet(
    visible: Boolean,
    currentPath: String,
    cachedRootDirs: List<CloudSpaceEntry>,
    showHidden: Boolean,
    onSelectPath: (String) -> Unit,
    onToggleShowHidden: () -> Unit,
    onDismiss: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val activeSection = resolveCloudSpaceMasterSection(currentPath)
    val visibleRootDirs = cachedRootDirs.filterNot { it.isHidden }
    val hiddenRootDirs = cachedRootDirs.filter { it.isHidden }

    MochySheetScaffold(
        visible = visible,
        onDismissRequest = onDismiss,
        sheetTitle = "快速跳转目录",
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(max = 520.dp)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp, vertical = 10.dp),
        ) {
            MochyText(
                text = "快速跳转目录",
                style = typography.heading,
                color = tokens.ink,
                modifier = Modifier.padding(start = 4.dp, bottom = 10.dp),
            )
            CloudSpaceTreeBranchPanel(
                currentPath = currentPath,
                activeSection = activeSection,
                visibleRootDirs = visibleRootDirs,
                hiddenRootDirs = hiddenRootDirs,
                showHidden = showHidden,
                onSelectPath = { target ->
                    onDismiss()
                    onSelectPath(target)
                },
                onToggleShowHidden = onToggleShowHidden,
            )
        }
    }
}
