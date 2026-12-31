/**
 * Jest configuration for the PeerRobots JavaScript suite (tests/)
 * 
 * Configures Jest for ES modules and provides comprehensive testing setup
 */

export default {
  // Test environment
  testEnvironment: process.env.PEER_SLOTS ? '<rootDir>/tools/floor/jest-turns.cjs' : 'node',
  
  // ANCHOR the collection rule. testMatch below is an
  // unanchored glob: applied from <rootDir> downward it matches at ANY depth, so
  // every nested copy of this repo — a `peer hire` worktree, an Agent-tool
  // worktree, a vendored checkout, an extracted tarball — gets its suite
  // collected too. A denylist over an unbounded rule can only ever be one name
  // behind reality, which is why this bug happened twice (chore 1773c51, then
  // 65d56a4). `roots` bounds the crawl structurally instead, the same property
  // `go test ./...` gets for free from nested go.mod markers — and it names no
  // worktree directory at all, so a third worktree root cannot reintroduce this.
  // The inverse risk it creates (a test outside tests/ silently NOT collected)
  // is what tests/unit/jest-collection-anchor.test.js exists to catch; that test
  // pins the rule from both sides and is the reason this line is safe.
  roots: ['<rootDir>/tests'],

  // Test file patterns. These match against files found within `roots`, so the
  // `**/tests/**` prefix still resolves <rootDir>/tests/unit/x.test.js.
  testMatch: [
    '**/tests/**/*.test.js',
    '**/tests/**/*.spec.js'
  ],

  // Defense in depth only. With `roots` anchored these entries are no longer
  // load-bearing — they cost nothing and are kept deliberately, but nothing
  // should ever again be fixed by adding a name here (see the anchor note).
  //
  // The worktree entries MUST stay `<rootDir>`-anchored. These are regexes
  // matched against ABSOLUTE paths, so a bare '/.claude/worktrees/' also matches
  // the path of a checkout that IS a worktree — which made the repo unable to
  // test itself from inside one, and every Wave 3 lane ran in exactly that
  // position. Anchoring keeps nested worktrees excluded while leaving the
  // current checkout testable wherever it happens to live.
  testPathIgnorePatterns: [
    '/node_modules/',
    '<rootDir>/.claude/worktrees/',
    '<rootDir>/.peerrobots/worktrees/'
  ],
  
  // ES Modules support
  preset: null,
  transform: {
    '^.+\\.js$': ['babel-jest', { presets: [['@babel/preset-env', { targets: { node: 'current' } }]] }]
  },
  transformIgnorePatterns: [
    'node_modules/(?!(@jest/transform|@jest/globals)/)'
  ],
  
  // Coverage configuration
  collectCoverage: false, // Enable manually with --coverage flag
  coverageDirectory: 'coverage',
  coverageReporters: ['text', 'lcov', 'html'],
  collectCoverageFrom: [
    '*.js',
    '!jest.config.js',
    '!coverage/**',
    '!node_modules/**',
    '!tests/**',
    '!scripts/**'
  ],
  coverageThreshold: {
    global: {
      branches: 70,
      functions: 70,
      lines: 70,
      statements: 70
    }
  },

  // Test setup and teardown
  setupFilesAfterEnv: ['<rootDir>/tests/setup.js'],
  
  // Mock configuration
  clearMocks: true,
  restoreMocks: true,

  // Timeout configuration
  testTimeout: 10000,

  // Verbose output for better debugging
  verbose: true,
  
  // Module file extensions
  moduleFileExtensions: ['js', 'json'],

  // Module resolution
  modulePathIgnorePatterns: ['<rootDir>/node_modules/', '<rootDir>/coverage/']
};