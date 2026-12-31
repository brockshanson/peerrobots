const { spawn } = require('child_process');
const path = require('path');
const { TestEnvironment } = require('jest-environment-node');

const env = { ...process.env };
delete process.env.PEER_SLOTS;
delete process.env.PEER_SLOTS_LOW;

module.exports = class OneTurnPerTestFile extends TestEnvironment {
  async setup() {
    await super.setup();
    this.turn = spawn('python3', ['-I', path.join(__dirname, 'slots.py'), 'hold'], { env, stdio: ['pipe', 'pipe', 'inherit'] });
    await new Promise((resolve, reject) => {
      this.turn.stdout.once('data', resolve);
      this.turn.once('error', reject);
      this.turn.once('exit', (code) => reject(new Error(`slots.py ended with ${code}`)));
    });
  }

  async teardown() {
    this.turn?.stdin.end();
    await super.teardown();
  }
};
