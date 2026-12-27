package com.mochy.android.designsystem.brands

import androidx.compose.ui.graphics.Color

// Exact Web brand SVGs shard C: XAI, META, OPENROUTER, SILICONFLOW, BAILIAN, AIHUBMIX.
internal object BrandSvgPathsC {
    fun spec(vendor: ModelVendor, isDark: Boolean): BrandSvgSpec? = when (vendor) {
        ModelVendor.XAI -> BrandSvgSpec(
            vendor = ModelVendor.XAI,
            tileViewBox = BrandViewBox(-2.28f, -2.28f, 28.56f, 28.56f),
            avatarViewBox = BrandViewBox(-5.33f, -5.33f, 34.65f, 34.65f),
            groundColor = BrandColorTokens.paper(isDark),
            hasOwnGround = false,
            layers = listOf(
                BrandLayer(
                    d = XAI_D,
                    paint = BrandPaint.Solid(BrandColorTokens.monoFg(isDark)),
                    evenOdd = true,
                ),
            ),
        )
        ModelVendor.META -> {
            val meta0 = if (isDark) Color(0xFF469DFF) else Color(0xFF0064E1)
            val meta1 = if (isDark) Color(0xFF62B1FF) else Color(0xFF0073EE)
            val meta2 = if (isDark) Color(0xFF82C4FF) else Color(0xFF0082FB)
            BrandSvgSpec(
                vendor = ModelVendor.META,
                tileViewBox = BrandViewBox(-31.63f, -79.91f, 350.82f, 350.82f),
                avatarViewBox = BrandViewBox(-42.05f, -90.33f, 371.67f, 371.67f),
                groundColor = BrandColorTokens.paper(isDark),
                hasOwnGround = false,
                layers = listOf(
                    BrandLayer(META_0_D, BrandPaint.Solid(meta2)),
                    BrandLayer(
                        META_1_D,
                        BrandPaint.LinearGradient(
                            startX = 61f,
                            startY = 117f,
                            endX = 259f,
                            endY = 127f,
                            stops = listOf(
                                0f to meta0,
                                0.40f to meta0,
                                0.83f to meta1,
                                1f to meta2,
                            ),
                        ),
                    ),
                    BrandLayer(
                        META_2_D,
                        BrandPaint.LinearGradient(
                            startX = 45f,
                            startY = 139f,
                            endX = 45f,
                            endY = 66f,
                            stops = listOf(0f to meta2, 1f to meta0),
                        ),
                    ),
                ),
            )
        }
        ModelVendor.OPENROUTER -> BrandSvgSpec(
            vendor = ModelVendor.OPENROUTER,
            tileViewBox = BrandViewBox(-125.06f, -272.26f, 1274.13f, 1274.13f),
            avatarViewBox = BrandViewBox(-201.37f, -348.57f, 1426.74f, 1426.74f),
            groundColor = if (isDark) BrandColorTokens.PaperDark else BrandColorTokens.OpenRouterGroundLight,
            hasOwnGround = true,
            layers = listOf(
                BrandLayer(OPENROUTER_D, BrandPaint.Solid(BrandColorTokens.OpenRouterFg)),
            ),
        )
        ModelVendor.SILICONFLOW -> BrandSvgSpec(
            vendor = ModelVendor.SILICONFLOW,
            tileViewBox = BrandViewBox(-5.07f, -18.90f, 63.14f, 63.14f),
            avatarViewBox = BrandViewBox(-6.90f, -20.73f, 66.80f, 66.80f),
            groundColor = BrandColorTokens.paper(isDark),
            hasOwnGround = false,
            layers = listOf(
                BrandLayer(
                    SILICONFLOW_D,
                    BrandPaint.Solid(
                        if (isDark) BrandColorTokens.SiliconFlowFgDark else BrandColorTokens.SiliconFlowFgLight,
                    ),
                ),
            ),
        )
        ModelVendor.BAILIAN -> {
            val blue = BrandPaint.Solid(if (isDark) Color(0xFF648EFF) else Color(0xFF1C54E3))
            val violet = BrandPaint.Solid(if (isDark) Color(0xFF9E7FFF) else Color(0xFF7347FF))
            val deep = BrandPaint.Solid(if (isDark) Color(0xFF547CFF) else Color(0xFF0423DA))
            val cyanBright = BrandPaint.Solid(Color(0xFF00EAD1))
            BrandSvgSpec(
                vendor = ModelVendor.BAILIAN,
                tileViewBox = BrandViewBox(-4.55f, -4.22f, 32.44f, 32.44f),
                avatarViewBox = BrandViewBox(-5.24f, -4.91f, 33.82f, 33.82f),
                groundColor = BrandColorTokens.paper(isDark),
                hasOwnGround = false,
                layers = listOf(
                    BrandLayer(BAILIAN_0_D, blue),
                    BrandLayer(BAILIAN_1_D, BrandPaint.Solid(Color(0xFFAA9AFF))),
                    BrandLayer(BAILIAN_2_D, cyanBright),
                    BrandLayer(BAILIAN_3_D, BrandPaint.Solid(Color(0xFF00CEC9))),
                    BrandLayer(BAILIAN_4_D, cyanBright),
                    BrandLayer(BAILIAN_5_D, violet),
                    BrandLayer(BAILIAN_6_D, deep),
                ),
            )
        }
        ModelVendor.AIHUBMIX -> BrandSvgSpec(
            vendor = ModelVendor.AIHUBMIX,
            tileViewBox = BrandViewBox(2.99f, 3.30f, 26.78f, 26.78f),
            avatarViewBox = BrandViewBox(2.20f, 2.51f, 28.36f, 28.36f),
            groundColor = BrandColorTokens.AiHubMixGround,
            hasOwnGround = true,
            layers = listOf(
                BrandLayer(
                    d = AIHUBMIX_D,
                    paint = BrandPaint.Solid(BrandColorTokens.White),
                    evenOdd = true,
                ),
            ),
        )
        else -> null
    }

    private const val XAI_D =
        "M6.469 8.776L16.512 23h-4.464L2.005 8.776H6.47zm-.004 7.9l2.233 3.164L6.467 23H2l4.465-6.324zM22 2.582V23h-3.659V7.764L22 2.582zM22 1l-9.952 14.095-2.233-3.163L17.533 1H22z"

    private const val META_0_D =
        "m31.06,125.96c0,10.98 2.41,19.41 5.56,24.51 4.13,6.68 10.29,9.51 16.57,9.51 8.1,0 15.51-2.01 29.79-21.76 11.44-15.83 24.92-38.05 33.99-51.98l15.36-23.6c10.67-16.39 23.02-34.61 37.18-46.96 11.56-10.08 24.03-15.68 36.58-15.68 21.07,0 41.14,12.21 56.5,35.11 16.81,25.08 24.97,56.67 24.97,89.27 0,19.38-3.82,33.62-10.32,44.87-6.28,10.88-18.52,21.75-39.11,21.75l0-31.02c17.63,0 22.03-16.2 22.03-34.74 0-26.42-6.16-55.74-19.73-76.69-9.63-14.86-22.11-23.94-35.84-23.94-14.85,0-26.8,11.2-40.23,31.17-7.14,10.61-14.47,23.54-22.7,38.13l-9.06,16.05c-18.2,32.27-22.81,39.62-31.91,51.75-15.95,21.24-29.57,29.29-47.5,29.29-21.27,0-34.72-9.21-43.05-23.09-6.8-11.31-10.14-26.15-10.14-43.06z"
    private const val META_1_D =
        "m24.49,37.3c14.24-21.95 34.79-37.3 58.36-37.3 13.65,0 27.22,4.04 41.39,15.61 15.5,12.65 32.02,33.48 52.63,67.81l7.39,12.32c17.84,29.72 27.99,45.01 33.93,52.22 7.64,9.26 12.99,12.02 19.94,12.02 17.63,0 22.03-16.2 22.03-34.74l27.4-.86c0,19.38-3.82,33.62-10.32,44.87-6.28,10.88-18.52,21.75-39.11,21.75-12.8,0-24.14-2.78-36.68-14.61-9.64-9.08-20.91-25.21-29.58-39.71l-25.79-43.08c-12.94-21.62-24.81-37.74-31.68-45.04-7.39-7.85-16.89-17.33-32.05-17.33-12.27,0-22.69,8.61-31.41,21.78z"
    private const val META_2_D =
        "m82.35,31.23c-12.27,0-22.69,8.61-31.41,21.78-12.33,18.61-19.88,46.33-19.88,72.95 0,10.98 2.41,19.41 5.56,24.51l-26.48,17.44c-6.8-11.31-10.14-26.15-10.14-43.06 0-30.75 8.44-62.8 24.49-87.55 14.24-21.95 34.79-37.3 58.36-37.3z"

    private const val OPENROUTER_D =
        "M795.893 0C915.776 0 1012.95 97.9963 1012.95 218.88C1012.95 339.764 915.776 437.76 795.893 437.76L1011.2 654.869C1038.55 682.447 1019.18 729.6 980.504 729.6H361.77C161.97 729.6 0 566.273 0 364.8C0 163.327 161.97 0 361.77 0L795.893 0ZM361.77 145.92C241.89 145.92 144.708 243.916 144.708 364.8C144.708 485.684 241.89 583.68 361.77 583.68C481.649 583.68 578.831 485.684 578.831 364.8C578.831 243.916 481.649 145.92 361.77 145.92Z"

    private const val SILICONFLOW_D =
        "M50.7172 0H27.6622C26.3877 0 25.3586 1.03397 25.3586 2.30358V9.21911C25.3586 10.4935 24.3294 11.5227 23.055 11.5227H2.30357C1.02914 11.5227 0 12.5567 0 13.8263V23.0502C0 24.3246 1.03395 25.3538 2.30357 25.3538H25.3586C26.633 25.3538 27.6622 24.3198 27.6622 23.0502V16.1347C27.6622 14.8602 28.6913 13.8311 29.9657 13.8311H50.7172C51.9916 13.8311 53.0207 12.7971 53.0207 11.5275V2.30358C53.0207 1.02916 51.9868 0 50.7172 0Z"

    private const val BAILIAN_0_D = "M6.336 8.919v6.162l5.335-3.083L6.337 8.92z"
    private const val BAILIAN_1_D =
        "M21.394 5.288s-.006-.006-.01-.006L17.01 2.754 6.336 8.92l5.335 3.082 9.701-5.6.016-.01a.635.635 0 00.006-1.1v-.003z"
    private const val BAILIAN_2_D =
        "M21.71 12.465a.62.62 0 00-.316.085s-.006 0-.009.003l-4.375 2.528 5.05 2.915h.006a2.06 2.06 0 00.28-1.04v-3.855a.637.637 0 00-.636-.636z"
    private const val BAILIAN_3_D =
        "M22.06 17.996l-5.05-2.915L6.34 21.242l4.27 2.465s.016.006.022.012a2.102 2.102 0 002.093 0c.006-.003.016-.006.022-.012l8.538-4.93c.003 0 .006-.003.01-.006.321-.183.589-.45.775-.772h-.006l-.004-.003z"
    private const val BAILIAN_4_D =
        "M11.672 11.998l-5.336 3.083-1.444.832-3.605 2.083H1.28c.173.303.416.555.709.738l.078.044.016.01.02.012 4.232 2.442 10.671-6.161-5.335-3.082z"
    private const val BAILIAN_5_D =
        "M12.74.29c-.1-.06-.208-.107-.315-.148-.02-.006-.038-.016-.057-.022a2.121 2.121 0 00-.7-.12c-.233 0-.457.038-.668.11l-.031.01a2.196 2.196 0 00-.372.17L2.068 5.222s-.003 0-.006.003c-.324.183-.592.451-.781.773h.006l5.049 2.918L17.01 2.758 12.74.29z"
    private const val BAILIAN_6_D =
        "M1.287 6.001H1.28A2.06 2.06 0 001 7.041v9.915c0 .378.1.735.28 1.043h.007l5.049-2.918V8.919l-5.05-2.918z"

    private const val AIHUBMIX_D =
        "M15.3665 11.1906C15.4915 10.3323 15.7686 9.23021 16.1978 7.88437L16.379 7.32812L16.5603 7.88437C16.9894 9.23021 17.2665 10.3323 17.3915 11.1906C17.4873 11.8198 17.4873 12.6198 17.3915 13.5906C17.2957 14.5656 17.2957 15.3719 17.3915 16.0094C17.5332 16.9427 17.9603 17.7177 18.6728 18.3344C19.3978 18.9635 20.2373 19.2781 21.1915 19.2781C22.2498 19.2781 23.154 18.9052 23.904 18.1594C24.6498 17.4135 25.0269 16.5135 25.0353 15.4594C25.0394 14.526 25.1353 13.4969 25.3228 12.3719C25.4144 11.8094 25.5082 11.3385 25.604 10.9594L25.729 10.4469L25.954 10.9219C26.5998 12.2885 26.9373 13.7302 26.9665 15.2469V15.4594C26.9665 16.8969 26.6894 18.2698 26.1353 19.5781C25.5978 20.849 24.8415 21.9719 23.8665 22.9469C22.8873 23.9219 21.7644 24.6781 20.4978 25.2156C19.1894 25.7698 17.8165 26.0469 16.379 26.0469C14.9415 26.0469 13.5686 25.7698 12.2603 25.2156C10.9936 24.6781 9.87067 23.9219 8.8915 22.9469C7.9165 21.9719 7.16025 20.849 6.62275 19.5781C6.06859 18.2698 5.7915 16.8969 5.7915 15.4594V15.2469C5.82067 13.7302 6.15817 12.2885 6.804 10.9219L7.029 10.4469L7.154 10.9594C7.24984 11.3385 7.34359 11.8094 7.43525 12.3719C7.62275 13.4969 7.71859 14.526 7.72275 15.4594C7.73109 16.5135 8.10817 17.4135 8.854 18.1594C9.604 18.9052 10.5082 19.2781 11.5665 19.2781C12.5207 19.2781 13.3603 18.9635 14.0853 18.3344C14.7978 17.7177 15.2248 16.9427 15.3665 16.0094C15.4623 15.3719 15.4623 14.5656 15.3665 13.5906C15.2707 12.6198 15.2707 11.8198 15.3665 11.1906ZM16.379 24.1156C17.8415 24.1156 19.2123 23.7698 20.4915 23.0781C21.398 22.5903 22.1853 21.9688 22.8532 21.2138C22.9365 21.1196 22.8383 20.9762 22.7169 21.0091C22.2248 21.1426 21.7163 21.2094 21.1915 21.2094C20.1498 21.2094 19.1811 20.9469 18.2853 20.4219C17.5614 20 16.9616 19.4522 16.4859 18.7785C16.4341 18.7052 16.3239 18.7052 16.2721 18.7785C15.7964 19.4522 15.1966 20 14.4728 20.4219C13.5769 20.9469 12.6082 21.2094 11.5665 21.2094C11.0417 21.2094 10.5332 21.1426 10.0411 21.0091C9.91969 20.9762 9.82146 21.1196 9.90481 21.2138C10.5728 21.9688 11.36 22.5903 12.2665 23.0781C13.5457 23.7698 14.9165 24.1156 16.379 24.1156Z"
}
