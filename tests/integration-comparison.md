# Integration Method Comparison Test

## Test Tasks

### Task 1: Simple Factual Question
**Prompt:** "What are the three main benefits of using dependency injection in software design? Provide a brief explanation of each."
**Expected:** Clear, accurate explanation of DI benefits
**Evaluation:** Accuracy, completeness, clarity (1-5 scale each)

### Task 2: Code Review
**Prompt:** Review this function and identify any bugs, security issues, or improvements:
```javascript
function processUserInput(input) {
  const query = "SELECT * FROM users WHERE name = '" + input + "'";
  const result = db.execute(query);
  if (result.length = 0) {
    return null;
  }
  return result[0];
}
```
**Expected bugs:**
1. SQL injection vulnerability
2. Assignment instead of comparison (`=` vs `===`)
3. No input validation

**Evaluation:** Bugs found (0-3), false positives, explanation quality

### Task 3: Implementation Task
**Prompt:** "Write a JavaScript function called `debounce` that takes a function and a delay in milliseconds, and returns a debounced version that only executes after the delay has passed without another call."
**Expected:** Working debounce implementation
**Evaluation:** Correctness, edge cases handled, code quality

### Task 4: Multi-turn Debugging (Orchestrated only)
**Scenario:** Iterative debugging where each agent builds on the other's findings
**Not applicable to file-based or single MCP calls**

## Metrics

| Metric | How to Measure |
|--------|----------------|
| Latency | Time from request to response |
| Token usage | From Codex session output |
| Quality | Rubric score (1-5) |
| Reliability | Success/failure |

## Results

### Summary

| Method | Best For | Latency | Token Efficiency | Setup Complexity |
|--------|----------|---------|------------------|------------------|
| **Codex CLI** | Quick Q&A, code gen | 4-6s | High (~1.2k) | Low |
| **File-based** | Detailed reviews, auditable | 30-42s | Lower (~5-8k) | Medium |
| **Orchestrated** | Multi-turn collaboration | N/A | N/A | High |

### Detailed Results

| Method | Task | Latency | Tokens | Quality | Notes |
|--------|------|---------|--------|---------|-------|
| Codex CLI | Task 1 (DI) | 6s | 1,164 | 5/5 | Concise, accurate |
| File-based | Task 1 (DI) | ~30s | ~4,991 | 5/5 | Thorough, structured |
| Codex CLI | Task 2 (Review) | 6s | 1,296 | 5/5 | Found 3/3 bugs + extras |
| File-based | Task 2 (Review) | 42s | 8,139 | 5/5 | Detailed analysis, recommendations |
| Codex CLI | Task 3 (Debounce) | 4s | 1,152 | 5/5 | Working code provided |
| File-based | Task 3 (Debounce) | 40s | 8,605 | 4/5 | Explained pattern, no code |
| Orchestrated | Task 1-3 | N/A | N/A | N/A | Designed for multi-turn |

## Recommendations

### When to use each method:

**1. Codex CLI (`codex exec`)**
- ✅ Quick consultations and code generation
- ✅ When latency matters (<10s responses)
- ✅ Token-efficient for simple queries
- ❌ Limited reasoning depth (no high-effort mode)

**2. File-based Handoff (`/codex` skill)**
- ✅ Detailed peer reviews and audits
- ✅ When you need structured responses with recommendations
- ✅ Auditable trail in `.agents/codex/archive/`
- ✅ High reasoning effort mode available
- ❌ Higher latency (30-45s)
- ❌ Higher token usage

**3. Orchestrated Session (`/peer` skill)**
- ✅ Multi-turn iterative debugging
- ✅ Complex tasks requiring back-and-forth
- ✅ Shared state and file ownership
- ❌ Requires both agents actively participating
- ❌ Overhead for simple queries

## Key Insights

1. **Latency vs Depth tradeoff**: Codex CLI is 5-7x faster but file-based provides deeper analysis with high reasoning effort mode

2. **Token efficiency**: Codex CLI uses ~7x fewer tokens for similar quality on simple tasks

3. **Use case fit**: Match the method to the task complexity:
   - Simple → CLI
   - Review/Audit → File-based
   - Collaborative → Orchestrated
