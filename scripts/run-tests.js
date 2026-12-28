#!/usr/bin/env node


import { spawn } from 'child_process';
import { existsSync } from 'fs';
import { join } from 'path';

const colors = {
  reset: '\x1b[0m',
  red: '\x1b[31m',
  green: '\x1b[32m',
  yellow: '\x1b[33m',
  blue: '\x1b[34m',
  cyan: '\x1b[36m',
  bold: '\x1b[1m'
};

function log(message, color = colors.reset) {
  console.log(`${color}${message}${colors.reset}`);
}

function logHeader(message) {
  log(`\n${colors.bold}${colors.blue}=== ${message} ===${colors.reset}`);
}

function logSuccess(message) {
  log(`✅ ${message}`, colors.green);
}

function logError(message) {
  log(`❌ ${message}`, colors.red);
}

function logWarning(message) {
  log(`⚠️  ${message}`, colors.yellow);
}

function logInfo(message) {
  log(`ℹ️  ${message}`, colors.cyan);
}

async function runCommand(command, args = [], options = {}) {
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, {
      stdio: 'inherit',
      shell: true,
      ...options
    });

    child.on('close', (code) => {
      if (code === 0) {
        resolve(code);
      } else {
        reject(new Error(`Command failed with exit code ${code}`));
      }
    });

    child.on('error', (error) => {
      reject(error);
    });
  });
}

async function checkEnvironment() {
  logHeader('Environment Check');
  
  try {
    const nodeVersion = process.version;
    logInfo(`Node.js version: ${nodeVersion}`);
    
    const majorVersion = parseInt(nodeVersion.slice(1).split('.')[0]);
    if (majorVersion < 18) {
      logWarning('Node.js version should be 18 or higher');
    } else {
      logSuccess('Node.js version is compatible');
    }
  } catch (error) {
    logError('Failed to check Node.js version');
  }

  try {
    await runCommand('npm', ['--version'], { stdio: 'pipe' });
    logSuccess('npm is available');
  } catch (error) {
    logError('npm is not available');
    return false;
  }

  if (existsSync('node_modules')) {
    logSuccess('Dependencies are installed');
  } else {
    logWarning('Dependencies not found, installing...');
    try {
      await runCommand('npm', ['install']);
      logSuccess('Dependencies installed successfully');
    } catch (error) {
      logError('Failed to install dependencies');
      return false;
    }
  }

  const testDirs = ['tests/unit', 'tests/integration', 'tests/fixtures'];
  let testFilesFound = false;
  
  for (const dir of testDirs) {
    if (existsSync(dir)) {
      logSuccess(`Test directory found: ${dir}`);
      testFilesFound = true;
    } else {
      logWarning(`Test directory not found: ${dir}`);
    }
  }

  if (!testFilesFound) {
    logError('No test directories found');
    return false;
  }

  return true;
}

async function runUnitTests() {
  logHeader('Running Unit Tests');
  
  try {
    await runCommand('npm', ['run', 'test:unit']);
    logSuccess('Unit tests passed');
    return true;
  } catch (error) {
    logError('Unit tests failed');
    return false;
  }
}

async function runIntegrationTests() {
  logHeader('Running Integration Tests');
  
  try {
    await runCommand('npm', ['run', 'test:integration']);
    logSuccess('Integration tests passed');
    return true;
  } catch (error) {
    logError('Integration tests failed');
    return false;
  }
}

async function runCoverageTests() {
  logHeader('Running Tests with Coverage');
  
  try {
    await runCommand('npm', ['run', 'test:coverage']);
    logSuccess('Coverage tests completed');
    
    if (existsSync('coverage')) {
      logInfo('Coverage report generated in ./coverage directory');
      
      if (existsSync('coverage/lcov-report/index.html')) {
        logInfo('HTML coverage report: ./coverage/lcov-report/index.html');
      }
    }
    
    return true;
  } catch (error) {
    logError('Coverage tests failed');
    return false;
  }
}

async function runSmokeTests() {
  logHeader('Running Smoke Tests');
  
  const env = {
    ...process.env,
    RUN_SMOKE_TESTS: 'true',
    NODE_ENV: 'test'
  };
  
  try {
    await runCommand('npx', ['jest', '--testNamePattern="smoke test"'], { env });
    logSuccess('Smoke tests passed');
    return true;
  } catch (error) {
    logError('Smoke tests failed');
    return false;
  }
}

async function runLinting() {
  logHeader('Running Code Linting');
  
  const eslintConfigs = ['.eslintrc.js', '.eslintrc.json', 'eslint.config.js'];
  const hasEslintConfig = eslintConfigs.some(config => existsSync(config));
  
  if (hasEslintConfig) {
    try {
      await runCommand('npx', ['eslint', '.', '--ext', '.js', '--ignore-pattern', 'node_modules', '--ignore-pattern', 'coverage']);
      logSuccess('Linting passed');
      return true;
    } catch (error) {
      logError('Linting failed');
      return false;
    }
  } else {
    logWarning('No ESLint configuration found, skipping linting');
    return true;
  }
}

async function runSecurityAudit() {
  logHeader('Running Security Audit');
  
  try {
    await runCommand('npm', ['audit', '--audit-level=moderate']);
    logSuccess('Security audit passed');
    return true;
  } catch (error) {
    logWarning('Security audit found issues - review npm audit output');
    return true; // Don't fail build for audit warnings
  }
}

async function generateReport(results) {
  logHeader('Test Summary Report');
  
  const total = Object.keys(results).length;
  const passed = Object.values(results).filter(result => result === true).length;
  const failed = total - passed;
  
  log(`\nTotal test suites: ${total}`);
  log(`Passed: ${passed}`, passed > 0 ? colors.green : colors.reset);
  log(`Failed: ${failed}`, failed > 0 ? colors.red : colors.reset);
  
  log('\nDetailed Results:');
  for (const [suite, result] of Object.entries(results)) {
    const status = result ? '✅ PASS' : '❌ FAIL';
    const color = result ? colors.green : colors.red;
    log(`  ${status} ${suite}`, color);
  }
  
  if (failed === 0) {
    log('\n🎉 All tests passed!', colors.green);
    return true;
  } else {
    log(`\n💥 ${failed} test suite(s) failed`, colors.red);
    return false;
  }
}

async function main() {
  log(`${colors.bold}${colors.blue}Peer Review MCP Server - Test Runner${colors.reset}`);
  log('Starting comprehensive test execution...\n');

  const startTime = Date.now();
  
  const args = process.argv.slice(2);
  const runAll = args.length === 0 || args.includes('--all');
  const runUnit = runAll || args.includes('--unit');
  const runIntegration = runAll || args.includes('--integration');
  const runCoverage = runAll || args.includes('--coverage');
  const runSmoke = args.includes('--smoke');
  const runLint = runAll || args.includes('--lint');
  const runAudit = runAll || args.includes('--audit');
  const skipEnvCheck = args.includes('--skip-env-check');

  const results = {};

  try {
    if (!skipEnvCheck) {
      const envOk = await checkEnvironment();
      if (!envOk) {
        logError('Environment check failed');
        process.exit(1);
      }
    }

    if (runUnit) {
      results['Unit Tests'] = await runUnitTests();
    }

    if (runIntegration) {
      results['Integration Tests'] = await runIntegrationTests();
    }

    if (runCoverage) {
      results['Coverage Tests'] = await runCoverageTests();
    }

    if (runSmoke) {
      results['Smoke Tests'] = await runSmokeTests();
    }

    if (runLint) {
      results['Linting'] = await runLinting();
    }

    if (runAudit) {
      results['Security Audit'] = await runSecurityAudit();
    }

    const success = await generateReport(results);
    
    const endTime = Date.now();
    const duration = ((endTime - startTime) / 1000).toFixed(2);
    
    log(`\nTotal execution time: ${duration}s`);
    
    if (success) {
      logSuccess('Test execution completed successfully');
      process.exit(0);
    } else {
      logError('Test execution completed with failures');
      process.exit(1);
    }

  } catch (error) {
    logError(`Test execution failed: ${error.message}`);
    process.exit(1);
  }
}

if (process.argv.includes('--help') || process.argv.includes('-h')) {
  console.log(`
Usage: node scripts/run-tests.js [options]

Options:
  --all               Run all test suites (default)
  --unit              Run unit tests only
  --integration       Run integration tests only
  --coverage          Run tests with coverage
  --smoke             Run smoke tests only
  --lint              Run code linting
  --audit             Run security audit
  --skip-env-check    Skip environment validation
  --help, -h          Show this help message

Examples:
  node scripts/run-tests.js                    # Run all tests
  node scripts/run-tests.js --unit             # Run unit tests only
  node scripts/run-tests.js --coverage --lint  # Run coverage and linting
  node scripts/run-tests.js --smoke            # Run smoke tests only
`);
  process.exit(0);
}

main().catch(error => {
  logError(`Unexpected error: ${error.message}`);
  process.exit(1);
});