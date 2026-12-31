const fs = require('node:fs');
const path = require('node:path');
const babel = require('@babel/core');

function quote(text) {
  return text.replace(/[$.*+?^{}()|[\]\\]/g, '\\$&');
}

function initializer(node, scope) {
  if (node?.type !== 'Identifier') return node;
  const binding = scope.getBinding(node.name);
  return binding?.constant ? binding.path.node.init : undefined;
}

function array(node, scope) {
  const value = initializer(node, scope);
  return value?.type === 'ArrayExpression' ? value.elements : null;
}

function call(node, method, owner) {
  return node?.type === 'CallExpression' && node.callee.property?.name === method
    && (!owner || node.callee.object.name === owner);
}

function listedFiles(node, scope) {
  const value = initializer(node, scope);
  const filter = call(value, 'sort') ? value.callee.object : value;
  if (!call(filter, 'filter')) return null;
  const list = filter.callee.object, test = filter.arguments[0];
  if (!call(list, 'readdirSync', 'fs') || !call(test?.body, 'endsWith')
      || test.params[0]?.name !== test.body.callee.object.name) return null;
  const suffix = test.body.arguments[0], dir = initializer(list.arguments[0], scope);
  if (suffix?.type !== 'StringLiteral' || !call(dir, 'join', 'path') || dir.arguments.length !== 2) return null;
  const base = initializer(dir.arguments[0], scope), child = dir.arguments[1];
  if (!call(base, 'resolve', 'path') || base.arguments.length !== 1 || !call(base.arguments[0], 'cwd', 'process')
      || child.type !== 'StringLiteral' || !/^[\w-]+$/.test(child.value)) return null;
  const folder = path.join(process.argv[2], child.value);
  if (!fs.lstatSync(folder).isDirectory()) throw Error('expected a local test data directory');
  return fs.readdirSync(folder).filter(file => file.endsWith(suffix.value));
}

function strings(rows) {
  if (rows?.length && rows.every(value => value?.type === 'StringLiteral')) {
    return rows.map(value => value.value);
  }
  return null;
}

function choices(values) {
  if (!values) return '.*';
  return values.length ? '(?:' + values.map(quote).join('|') + ')' : '(?!)';
}

function substitution(node, scope) {
  if (node.type === 'Identifier') {
    const decl = scope.getBinding(node.name)?.path;
    const loop = decl?.parentPath?.parentPath;
    if (decl?.isVariableDeclarator() && loop?.isForOfStatement()) {
      return choices(strings(array(loop.node.right, loop.scope)));
    }
  }
  if (node.type === 'CallExpression' && node.callee.property?.name === 'join'
      && node.arguments[0]?.type === 'StringLiteral') {
    const values = strings(array(node.callee.object, scope));
    if (values) return quote(values.join(node.arguments[0].value));
  }
  return '.*';
}

function registration({node, scope}) {
  let callee = node.callee;
  const each = callee.type === 'CallExpression' && callee.callee.property?.name === 'each';
  if (each) callee = callee.callee.object;
  if (callee.type === 'Identifier') {
    const init = initializer(callee, scope);
    if (init?.type === 'ConditionalExpression') callee = init;
  }
  if (callee.type === 'ConditionalExpression') callee = callee.consequent;
  if (['only', 'skip', 'concurrent', 'todo'].includes(callee.property?.name)) callee = callee.object;
  const suite = callee.name === 'describe';
  if (!suite && !['test', 'it', 'gitTest', 'mcpbTest'].includes(callee.name)) return;
  const arg = node.arguments[callee.name === 'gitTest' ? 2 : 0];
  if (!arg) return;
  let pattern;
  if (arg.type === 'StringLiteral') {
    pattern = quote(arg.value);
    if (each) {
      const rows = array(node.callee.arguments[0], scope);
      const first = rows?.map(row => row?.type === 'ArrayExpression' ? row.elements[0] : row);
      pattern = pattern.replace('%s', () => choices(strings(first) || listedFiles(node.callee.arguments[0], scope)));
      pattern = pattern.replace(/%[sdifjop#]/g, '.*');
    }
  } else if (arg.type === 'TemplateLiteral') {
    pattern = quote(arg.quasis[0].value.cooked);
    arg.expressions.forEach((expr, i) => {
      pattern += substitution(expr, scope) + quote(arg.quasis[i + 1].value.cooked);
    });
  } else return;
  return {suite, pattern};
}

function names(file) {
  const tree = babel.parseSync(fs.readFileSync(file, 'utf8'), {babelrc: false, configFile: false});
  const parents = [], patterns = [];
  babel.traverse(tree, {
    CallExpression: {
      enter(path) {
        const item = registration(path);
        if (!item) return;
        if (item.suite) parents.push(item.pattern);
        else patterns.push([...parents, item.pattern].join(' '));
      },
      exit(path) {
        if (registration(path)?.suite) parents.pop();
      },
    },
  });
  return patterns;
}

const files = JSON.parse(fs.readFileSync(0, 'utf8'));
process.stdout.write(JSON.stringify(Object.fromEntries(files.map(file => [file, names(file)]))));
