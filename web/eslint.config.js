import js from '@eslint/js'
import tseslint from 'typescript-eslint'
import pluginVue from 'eslint-plugin-vue'
import eslintConfigPrettier from 'eslint-config-prettier'
import globals from 'globals'

export default tseslint.config(
  // 忽略文件
  {
    ignores: ['dist/**', 'node_modules/**', '*.config.js', '*.config.ts'],
  },

  // JavaScript 基础规则
  js.configs.recommended,

  // TypeScript 规则
  ...tseslint.configs.recommended,

  // Vue 规则
  ...pluginVue.configs['flat/recommended'],

  // 浏览器环境全局变量
  {
    languageOptions: {
      globals: {
        ...globals.browser,
        ...globals.es2020,
        __COMMIT_HASH__: 'readonly',
      },
    },
  },

  // Vue 文件的 TypeScript 解析器配置
  {
    files: ['**/*.vue'],
    languageOptions: {
      parserOptions: {
        parser: tseslint.parser,
      },
    },
  },

  // 项目自定义规则
  {
    files: ['**/*.{ts,tsx,vue}'],
    rules: {
      // TypeScript 规则
      '@typescript-eslint/no-unused-vars': [
        'error',
        {
          argsIgnorePattern: '^_',
          varsIgnorePattern: '^_',
        },
      ],
      '@typescript-eslint/no-explicit-any': 'error',
      '@typescript-eslint/explicit-function-return-type': 'off',
      // noUncheckedIndexedAccess makes indexed reads on length-checked arrays,
      // typed arrays, and v-model drafts legitimately require `!`.
      '@typescript-eslint/no-non-null-assertion': 'off',

      // Vue 规则
      'vue/multi-word-component-names': 'off',
      'vue/no-v-html': 'error',
      'vue/require-default-prop': 'off',
      'vue/html-self-closing': [
        'warn',
        {
          html: {
            void: 'always',
            normal: 'never',
            component: 'always',
          },
        },
      ],

      // 通用规则
      'no-console': ['error', { allow: ['warn', 'error'] }],
      'no-debugger': 'error',
      'prefer-const': ['error', { ignoreReadBeforeAssign: true }],
      'no-var': 'error',
    },
  },

  // 单测与测试辅助模块允许在单文件内定义多个轻量 stub 组件
  {
    files: ['src/**/*.{test,spec}.ts', 'src/test/**/*.ts'],
    rules: {
      'vue/one-component-per-file': 'off',
      'vue/require-prop-types': 'off',
    },
  },

  // shared 层依赖方向约束：shared 不得反向依赖 features 或应用壳层
  {
    files: ['src/shared/**/*.{ts,tsx,vue}'],
    ignores: ['**/*.test.ts', '**/*.spec.ts'],
    rules: {
      'no-restricted-imports': [
        'error',
        {
          patterns: [
            {
              group: [
                '@/features',
                '@/features/**',
                '@/components',
                '@/components/**',
                '@/layout',
                '@/layout/**',
                '@/router',
                '@/router/**',
                '@/App.vue',
                '@/main',
              ],
              message: 'shared 层是底层基础设施，不能反向依赖 features 或应用壳层。',
            },
          ],
        },
      ],
    },
  },

  // feature 层依赖方向约束：feature -> shared（禁止反向依赖应用壳层）
  {
    files: ['src/features/**/*.{ts,tsx,vue}'],
    ignores: ['**/*.test.ts', '**/*.spec.ts'],
    rules: {
      'no-restricted-imports': [
        'error',
        {
          patterns: [
            {
              group: [
                '@/components',
                '@/components/**',
                '@/layout',
                '@/layout/**',
                '@/router',
                '@/router/**',
                '@/App.vue',
                '@/main',
              ],
              message: 'feature 层只能依赖自身或 shared 层，不能反向依赖应用壳层。',
            },
          ],
        },
      ],
    },
  },

  // Prettier 兼容（必须放在最后）
  eslintConfigPrettier
)
