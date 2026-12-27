package com.mochy.android.features.onboarding

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.BrandMark
import com.mochy.android.designsystem.brands.ModelVendor
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.symbols.AgentSymbol
import com.mochy.android.designsystem.symbols.AgentSymbolState
import com.mochy.android.designsystem.tokens.MochyTheme

@Composable
internal fun OnboardingBrandHeader(
    isSheetMode: Boolean,
    agentState: AgentSymbolState,
    reducedMotion: Boolean,
    compact: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val cornerRadius = if (compact) 11.dp else 14.dp
    val tileShape = RoundedCornerShape(cornerRadius)

    Column(
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(if (compact) 6.dp else 10.dp),
    ) {
        BrandMark(
            vendor = ModelVendor.MOCHY,
            isDark = tokens.isDark,
            size = if (compact) 40.dp else 56.dp,
            isTile = true,
            tileCornerRadius = cornerRadius,
            tileLineColor = tokens.line,
            contentDescription = "Mochy",
            modifier = Modifier.mochyElevation(MochyElevation.Card, tileShape),
        )

        Row(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyText(
                text = if (isSheetMode) "添加服务器" else "连接 Mochy",
                style = if (compact) typography.pageTitle else typography.displayXL,
                color = tokens.ink,
            )
            AgentSymbol(
                tint = tokens.accentInk,
                size = if (compact) 18.dp else 20.dp,
                state = agentState,
                dangerColor = tokens.dangerInk,
                reducedMotion = reducedMotion,
            )
        }

        MochyText(
            text = "离开电脑，也能掌控 Agent",
            style = if (compact) typography.caption else typography.body,
            color = tokens.ink2,
        )
    }
}
