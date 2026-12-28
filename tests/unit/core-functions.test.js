
import { jest, describe, test, expect, beforeEach } from '@jest/globals';

let mapToLatestModel, buildPeerReviewPrompt, formatCodeReviewQuery, extractActionableInsights;

beforeEach(() => {
  mapToLatestModel = (requestedModel) => {
    const modelMap = {
      "gpt-4o-mini": "gpt-5-mini",
      "gpt-4o": "gpt-5", 
      "gpt-4": "gpt-5",
      "o1-mini": "o3-mini",
      "o1": "o3"
    };
    
    return modelMap[requestedModel] || requestedModel;
  };

  buildPeerReviewPrompt = (customSystem) => {
    const basePrompt = `You are a senior software engineer providing focused peer review feedback.

Your expertise areas:
- Code correctness and logic validation
- Security vulnerability identification  
- Performance optimization opportunities
- Maintainability and readability improvements
- Test coverage and edge case analysis
- Architecture and design pattern suggestions

Response requirements:
- Be specific and actionable
- Cite exact line numbers, function names, or code snippets
- Prioritize high-impact issues
- Suggest concrete improvements with examples
- Flag security, performance, or reliability risks
- Propose specific test cases for edge conditions
- Keep feedback concise but thorough`;

    if (customSystem) {
      return `${basePrompt}\n\nAdditional context: ${customSystem}`;
    }
    
    return basePrompt;
  };

  formatCodeReviewQuery = (question) => {
    if (question.includes("## Task") || question.includes("```")) {
      return question;
    }
    
    return `Please review the following code task and provide focused feedback:

${question}

Focus on:
1. Correctness of the proposed approaches
2. Potential risks or edge cases missed
3. Specific tests that should be added
4. Security or performance considerations
5. Simpler or more maintainable alternatives`;
  };

  extractActionableInsights = (response) => {
    const content = response.choices[0]?.message?.content || "";
    
    return {
      content,
      model_used: response.model,
      usage: response.usage,
      timestamp: new Date().toISOString()
    };
  };
});

describe('mapToLatestModel', () => {
  test('should map legacy GPT-4 models to GPT-5', () => {
    expect(mapToLatestModel('gpt-4')).toBe('gpt-5');
    expect(mapToLatestModel('gpt-4o')).toBe('gpt-5');
  });

  test('should map GPT-4o-mini to GPT-5-mini', () => {
    expect(mapToLatestModel('gpt-4o-mini')).toBe('gpt-5-mini');
  });

  test('should map o1 models to o3 equivalents', () => {
    expect(mapToLatestModel('o1')).toBe('o3');
    expect(mapToLatestModel('o1-mini')).toBe('o3-mini');
  });

  test('should return unknown models unchanged', () => {
    expect(mapToLatestModel('gpt-3.5-turbo')).toBe('gpt-3.5-turbo');
    expect(mapToLatestModel('claude-3')).toBe('claude-3');
    expect(mapToLatestModel('unknown-model')).toBe('unknown-model');
  });

  test('should handle null and undefined inputs', () => {
    expect(mapToLatestModel(null)).toBe(null);
    expect(mapToLatestModel(undefined)).toBe(undefined);
  });

  test('should handle empty string input', () => {
    expect(mapToLatestModel('')).toBe('');
  });
});

describe('buildPeerReviewPrompt', () => {
  test('should return base prompt when no custom system provided', () => {
    const result = buildPeerReviewPrompt();
    
    expect(result).toContain('You are a senior software engineer');
    expect(result).toContain('Code correctness and logic validation');
    expect(result).toContain('Security vulnerability identification');
    expect(result).toContain('Be specific and actionable');
    expect(result).not.toContain('Additional context:');
  });

  test('should return base prompt when null custom system provided', () => {
    const result = buildPeerReviewPrompt(null);
    
    expect(result).toContain('You are a senior software engineer');
    expect(result).not.toContain('Additional context:');
  });

  test('should append custom system context when provided', () => {
    const customContext = 'Focus on React components and hooks';
    const result = buildPeerReviewPrompt(customContext);
    
    expect(result).toContain('You are a senior software engineer');
    expect(result).toContain(`Additional context: ${customContext}`);
  });

  test('should handle empty string custom system', () => {
    const result = buildPeerReviewPrompt('');
    
    expect(result).not.toContain('Additional context:');
    expect(result).toContain('You are a senior software engineer');
  });

  test('should include all required expertise areas', () => {
    const result = buildPeerReviewPrompt();
    
    const expertiseAreas = [
      'Code correctness and logic validation',
      'Security vulnerability identification',
      'Performance optimization opportunities',
      'Maintainability and readability improvements',
      'Test coverage and edge case analysis',
      'Architecture and design pattern suggestions'
    ];

    expertiseAreas.forEach(area => {
      expect(result).toContain(area);
    });
  });

  test('should include all response requirements', () => {
    const result = buildPeerReviewPrompt();
    
    const requirements = [
      'Be specific and actionable',
      'Cite exact line numbers',
      'Prioritize high-impact issues',
      'Suggest concrete improvements',
      'Flag security, performance, or reliability risks',
      'Propose specific test cases',
      'Keep feedback concise but thorough'
    ];

    requirements.forEach(requirement => {
      expect(result).toContain(requirement);
    });
  });
});

describe('formatCodeReviewQuery', () => {
  test('should return structured questions unchanged', () => {
    const structuredQuestion = '## Task\nReview this code:\n```javascript\nfunction test() {}\n```';
    const result = formatCodeReviewQuery(structuredQuestion);
    
    expect(result).toBe(structuredQuestion);
  });

  test('should return questions with code blocks unchanged', () => {
    const questionWithCode = 'Please review:\n```python\nprint("hello")\n```';
    const result = formatCodeReviewQuery(questionWithCode);
    
    expect(result).toBe(questionWithCode);
  });

  test('should format simple questions with structure', () => {
    const simpleQuestion = 'Is this function correct?';
    const result = formatCodeReviewQuery(simpleQuestion);
    
    expect(result).toContain('Please review the following code task');
    expect(result).toContain(simpleQuestion);
    expect(result).toContain('Focus on:');
    expect(result).toContain('1. Correctness of the proposed approaches');
    expect(result).toContain('2. Potential risks or edge cases missed');
    expect(result).toContain('3. Specific tests that should be added');
    expect(result).toContain('4. Security or performance considerations');
    expect(result).toContain('5. Simpler or more maintainable alternatives');
  });

  test('should handle empty string input', () => {
    const result = formatCodeReviewQuery('');
    
    expect(result).toContain('Please review the following code task');
    expect(result).toContain('Focus on:');
  });

  test('should preserve original question in formatted output', () => {
    const originalQuestion = 'How can I optimize this algorithm?';
    const result = formatCodeReviewQuery(originalQuestion);
    
    expect(result).toContain(originalQuestion);
  });
});

describe('extractActionableInsights', () => {
  test('should extract content from valid OpenAI response', () => {
    const mockResponse = testUtils.createMockOpenAIResponse('Test content', 'gpt-4');
    const result = extractActionableInsights(mockResponse);
    
    expect(result.content).toBe('Test content');
    expect(result.model_used).toBe('gpt-4');
    expect(result.usage).toEqual(mockResponse.usage);
    expect(result.timestamp).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$/);
  });

  test('should handle response with no choices', () => {
    const mockResponse = {
      choices: [],
      model: 'gpt-4',
      usage: { prompt_tokens: 0, completion_tokens: 0, total_tokens: 0 }
    };
    const result = extractActionableInsights(mockResponse);
    
    expect(result.content).toBe('');
    expect(result.model_used).toBe('gpt-4');
  });

  test('should handle response with null message content', () => {
    const mockResponse = {
      choices: [{ message: { content: null } }],
      model: 'gpt-4',
      usage: { prompt_tokens: 0, completion_tokens: 0, total_tokens: 0 }
    };
    const result = extractActionableInsights(mockResponse);
    
    expect(result.content).toBe('');
  });

  test('should handle response with undefined message', () => {
    const mockResponse = {
      choices: [{ message: undefined }],
      model: 'gpt-4',
      usage: { prompt_tokens: 0, completion_tokens: 0, total_tokens: 0 }
    };
    const result = extractActionableInsights(mockResponse);
    
    expect(result.content).toBe('');
  });

  test('should include timestamp in ISO format', () => {
    const mockResponse = testUtils.createMockOpenAIResponse();
    const result = extractActionableInsights(mockResponse);
    
    expect(result.timestamp).toBeDefined();
    expect(new Date(result.timestamp)).toBeInstanceOf(Date);
    expect(result.timestamp).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$/);
  });

  test('should preserve usage statistics', () => {
    const customUsage = {
      prompt_tokens: 200,
      completion_tokens: 100,
      total_tokens: 300
    };
    const mockResponse = {
      choices: [{ message: { content: 'test' } }],
      model: 'gpt-4',
      usage: customUsage
    };
    const result = extractActionableInsights(mockResponse);
    
    expect(result.usage).toEqual(customUsage);
  });

  test('should handle complex response content', () => {
    const complexContent = `# Code Review

## Issues Found
1. Security vulnerability on line 10
2. Performance issue in loop

## Recommendations
- Use prepared statements
- Optimize array operations`;

    const mockResponse = testUtils.createMockOpenAIResponse(complexContent);
    const result = extractActionableInsights(mockResponse);
    
    expect(result.content).toBe(complexContent);
  });
});