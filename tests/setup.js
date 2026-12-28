
import { jest } from '@jest/globals';

global.console = {
  ...console,
  error: jest.fn(),
  log: console.log,
  warn: console.warn,
  info: console.info,
};

process.env.NODE_ENV = 'test';
process.env.OPENAI_API_KEY = 'sk-test-key-for-testing-purposes-only-1234567890abcdef';
process.env.OPENAI_BASE_URL = 'https://api.openai.com/v1';

jest.setTimeout(10000);

afterEach(() => {
  jest.clearAllMocks();
  jest.restoreAllMocks();
});

global.testUtils = {
  createMockOpenAIResponse: (content = 'Mock response', model = 'gpt-4') => ({
    choices: [
      {
        message: {
          content,
          role: 'assistant'
        }
      }
    ],
    model,
    usage: {
      prompt_tokens: 100,
      completion_tokens: 50,
      total_tokens: 150
    }
  }),

  waitFor: (ms) => new Promise(resolve => setTimeout(resolve, ms)),

  suppressConsoleErrors: () => {
    const originalError = console.error;
    console.error = jest.fn();
    return () => {
      console.error = originalError;
    };
  }
};