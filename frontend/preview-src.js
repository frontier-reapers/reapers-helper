import * as THREE from 'three';
import { OrbitControls } from 'three/examples/jsm/controls/OrbitControls.js';

const ROOT_LATTICE_COLOR = 0xff4700;
const ATTACHED_LATTICE_COLOR = 0x8f3410;
const EXTERIOR_DOT_COLOR = 0xfafae5;
const EDGE_NORMAL_COLOR = 0xfafae5;

const ICONS = {
  turret: { key: 'turret', accent: '#ff4700', path: 'M12 2v5M12 17v5M2 12h5M17 12h5M12 7a5 5 0 1 0 0 10 5 5 0 0 0 0-10zM12 10.5a1.5 1.5 0 1 0 0 3 1.5 1.5 0 0 0 0-3z' },
  energy: { key: 'energy', accent: '#f5b841', path: 'M13 2 5 13h6l-1 9 9-12h-6z' },
  propulsion: { key: 'propulsion', accent: '#ff7a33', path: 'M12 3 5 12h4l-2 9 12-10h-4l2-8zM6 19l-2 2M18 19l2 2' },
  navigation: { key: 'navigation', accent: '#7cc4ff', path: 'M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20zM16 8l-2.5 6.5L7 17l2.5-6.5z' },
  sensors: { key: 'sensors', accent: '#8ee6b0', path: 'M12 12m-2 0a2 2 0 1 0 4 0 2 2 0 1 0-4 0M7.8 7.8a6 6 0 0 1 8.4 0M4.9 4.9a10 10 0 0 1 14.2 0M12 14v7M9 21h6' },
  communication: { key: 'communication', accent: '#7cc4ff', path: 'M12 5v14M7 9l5-4 5 4M5 14a7 7 0 0 1 14 0M8 17a4 4 0 0 1 8 0' },
  command: { key: 'command', accent: '#fafae5', path: 'M3 18h18v2H3zM4 16 6 7l6 4 6-4 2 9z' },
  storage: { key: 'storage', accent: '#d4a373', path: 'M4 7h16v13H4zM2 4h20v3H2zM9 12h6' },
  fuel: { key: 'fuel', accent: '#ff8c42', path: 'M12 3C8.5 8 6 11 6 14.5a6 6 0 0 0 12 0C18 11 15.5 8 12 3zM9.5 15a2.5 2.5 0 0 0 2.5 2.5' },
  industry: { key: 'industry', accent: '#e0b36a', path: 'M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8zM12 2v3M12 19v3M2 12h3M19 12h3M4.9 4.9l2.1 2.1M17 17l2.1 2.1M19.1 4.9 17 7M7 17l-2.1 2.1' },
  docking: { key: 'docking', accent: '#9bd1e5', path: 'M4 8h6v8H4zM14 8h6v8h-6zM10 12h4M7 5v3M17 5v3M7 16v3M17 16v3' },
  defense: { key: 'defense', accent: '#8ee6b0', path: 'M12 3 4 6v6c0 5 3.4 8.2 8 9.5 4.6-1.3 8-4.5 8-9.5V6z' },
  maintenance: { key: 'maintenance', accent: '#c9d1d3', path: 'M14.7 6.3a4 4 0 0 0-5.4 5.4L4 17l3 3 5.3-5.3a4 4 0 0 0 5.4-5.4l-2.3 2.3-2-2z' },
  cosmetic: { key: 'cosmetic', accent: '#e5c1ff', path: 'M12 3 20 12 12 21 4 12zM12 7l4 5-4 5-4-5z' },
  utility: { key: 'utility', accent: '#b8bcb2', path: 'M4 7h16M8 4v6M4 17h16M16 14v6M4 12h16M12 9v6' },
};

const BEHAVIOR_TO_ICON = {
  turret: 'turret', fire_control: 'turret', targeting_computer: 'turret', charge_rack: 'turret', handling_room: 'turret',
  capacitor: 'energy', casting_vector_controller: 'navigation', directional_scan: 'sensors',
  iff: 'communication', iff_beacon: 'communication', network_relay: 'communication',
  command_pod: 'command', nest: 'command', container: 'storage', launch_bay: 'storage',
  fuel_tank: 'fuel', assembler: 'industry', industry: 'industry', nursery: 'industry',
  docking_computer: 'docking', network_inventory: 'docking',
};

const SYSTEM_TO_ICON = {
  turrets: 'turret', energy: 'energy', propulsion: 'propulsion', navigation: 'navigation',
  sensors: 'sensors', communication: 'communication', command: 'command', storage: 'storage',
  industry: 'industry', docking: 'docking', defense: 'defense', maintenance: 'maintenance',
  cosmetic: 'cosmetic', utility: 'utility',
};

const CUBE_CORNERS = [
  [0, 0, 0], [0, 0, 1], [0, 1, 0], [0, 1, 1],
  [1, 0, 0], [1, 0, 1], [1, 1, 0], [1, 1, 1],
];

function resolveIcon(mod) {
  const byBehavior = BEHAVIOR_TO_ICON[mod.behavior];
  if (byBehavior && ICONS[byBehavior]) return ICONS[byBehavior];
  const bySystem = SYSTEM_TO_ICON[mod.system];
  if (bySystem && ICONS[bySystem]) return ICONS[bySystem];
  return ICONS.utility;
}

const textureCache = new Map();

function getModuleTexture(mod, placement) {
  const icon = resolveIcon(mod);
  const key = `${icon.key}:${placement}`;
  if (textureCache.has(key)) return textureCache.get(key);
  const size = 128;
  const canvas = document.createElement('canvas');
  canvas.width = size;
  canvas.height = size;
  const ctx = canvas.getContext('2d');
  if (!ctx) return null;

  const isExt = placement === 'exterior';
  const bg = isExt ? '#3b1d12' : '#1b242a';
  const border = isExt ? '#ff4700' : icon.accent;
  const stroke = isExt ? '#fafae5' : icon.accent;

  ctx.fillStyle = bg;
  ctx.fillRect(0, 0, size, size);
  ctx.strokeStyle = border;
  ctx.lineWidth = 6;
  ctx.strokeRect(3, 3, size - 6, size - 6);
  ctx.strokeStyle = 'rgba(250, 250, 229, 0.14)';
  ctx.lineWidth = 2;
  ctx.strokeRect(14, 14, size - 28, size - 28);

  if (typeof Path2D !== 'undefined') {
    ctx.save();
    ctx.translate(28, 28);
    ctx.scale(3, 3);
    ctx.strokeStyle = stroke;
    ctx.lineWidth = 1.65;
    ctx.lineCap = 'square';
    ctx.lineJoin = 'miter';
    ctx.stroke(new Path2D(icon.path));
    ctx.restore();
  }
  const tex = new THREE.CanvasTexture(canvas);
  tex.colorSpace = THREE.SRGBColorSpace;
  tex.needsUpdate = true;
  textureCache.set(key, tex);
  return tex;
}

function getSquareSprite() {
  const canvas = document.createElement('canvas');
  canvas.width = 16;
  canvas.height = 16;
  const ctx = canvas.getContext('2d');
  if (!ctx) return null;
  ctx.fillStyle = '#ffffff';
  ctx.fillRect(2, 2, 12, 12);
  return new THREE.CanvasTexture(canvas);
}

function resolveSections(catalog, layout) {
  const sections = (layout && layout.sections) || [];
  const connections = (layout && layout.connections) || [];
  const partMap = new Map(sections.map(s => [s.id, s.partTypeId]));
  const adj = new Map();
  for (const c of connections) {
    if (!adj.has(c.sectionA)) adj.set(c.sectionA, []);
    if (!adj.has(c.sectionB)) adj.set(c.sectionB, []);
    adj.get(c.sectionA).push({ fromConn: c.connectorA, toId: c.sectionB, toConn: c.connectorB, rotation: c.rotation || 0 });
    adj.get(c.sectionB).push({ fromConn: c.connectorB, toId: c.sectionA, toConn: c.connectorA, rotation: c.rotation || 0 });
  }
  const root = sections.find(s => s.root) || sections[0];
  const transforms = new Map();
  if (root) {
    transforms.set(root.id, { position: new THREE.Vector3(0, 0, 0), rotation: new THREE.Quaternion(0, 0, 0, 1) });
    const queue = [root.id];
    const qFlip = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(1, 0, 0), Math.PI);
    for (let i = 0; i < queue.length; i++) {
      const srcId = queue[i];
      const trA = transforms.get(srcId);
      const partA = catalog.partTypes[String(partMap.get(srcId))];
      for (const edge of adj.get(srcId) || []) {
        if (transforms.has(edge.toId)) continue;
        const partB = catalog.partTypes[String(partMap.get(edge.toId))];
        const locA = partA && partA.connectors && partA.connectors[String(edge.fromConn)];
        const locB = partB && partB.connectors && partB.connectors[String(edge.toConn)];
        if (!locA || !locB) continue;
        const qA = new THREE.Quaternion(...locA.rotation);
        const qB = new THREE.Quaternion(...locB.rotation);
        const qTwist = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(0, 1, 0), (edge.rotation * Math.PI) / 180);
        const rotB = trA.rotation.clone().multiply(qA).multiply(qFlip).multiply(qTwist).multiply(qB.clone().invert()).normalize();
        const worldConn = new THREE.Vector3(...locA.position).applyQuaternion(trA.rotation).add(trA.position);
        const posB = worldConn.sub(new THREE.Vector3(...locB.position).applyQuaternion(rotB));
        transforms.set(edge.toId, { position: posB, rotation: rotB });
        queue.push(edge.toId);
      }
    }
  }
  return sections.map(s => {
    const tr = transforms.get(s.id) || { position: new THREE.Vector3(0, 0, 0), rotation: new THREE.Quaternion(0, 0, 0, 1) };
    return { id: s.id, partTypeId: s.partTypeId, root: !!s.root, position: tr.position, rotation: tr.rotation };
  });
}

function sectionWorldPoint(section, part, coord, cellSize) {
  return new THREE.Vector3(
    part.cellOrigin[0] + cellSize * coord[0],
    part.cellOrigin[1] + cellSize * coord[1],
    part.cellOrigin[2] + cellSize * coord[2],
  ).applyQuaternion(section.rotation).add(section.position);
}

function addPointsBatch(group, bounds, positions, sprite, color, size, opacity) {
  if (positions.length === 0) return;
  const geo = new THREE.BufferGeometry();
  geo.setAttribute('position', new THREE.Float32BufferAttribute(positions, 3));
  geo.computeBoundingBox();
  if (geo.boundingBox) bounds.union(geo.boundingBox);
  const mat = new THREE.PointsMaterial({
    color, size, sizeAttenuation: false, transparent: true, opacity, depthWrite: false,
    ...(sprite ? { map: sprite, alphaTest: 0.1 } : {}),
  });
  group.add(new THREE.Points(geo, mat));
}

function resolveItemBox(item, part, cellSize) {
  if (item.kind === 'interior' && item.position && item.size) {
    return {
      center: [item.position[0] + item.size[0] / 2, item.position[1] + item.size[1] / 2, item.position[2] + item.size[2] / 2],
      dimensions: [(item.size[0] - 0.06) * cellSize, (item.size[1] - 0.06) * cellSize, (item.size[2] - 0.06) * cellSize],
    };
  }
  if (item.kind === 'port') {
    const conn = part.connectors && part.connectors[String(item.connectorId)];
    if (conn) {
      return {
        center: [
          (conn.position[0] - part.cellOrigin[0]) / cellSize,
          (conn.position[1] - part.cellOrigin[1]) / cellSize,
          (conn.position[2] - part.cellOrigin[2]) / cellSize,
        ],
        dimensions: [1.5, 1.5, 1.5],
      };
    }
    if (item.position) {
      return { center: [item.position[0] + 0.5, item.position[1] + 0.5, item.position[2] + 0.5], dimensions: [1.5, 1.5, 1.5] };
    }
    return null;
  }
  const ext = (part.exteriorCells || []).find(c => `${c.cell[0]},${c.cell[1]},${c.cell[2]}:${c.facing}` === item.point);
  if (!ext) return null;
  return { center: [ext.cell[0] + 0.5, ext.cell[1] + 0.5, ext.cell[2] + 0.5], dimensions: [1.1, 1.1, 1.1] };
}

function disposeGroup(group) {
  while (group.children.length > 0) {
    const child = group.children[0];
    group.remove(child);
    if (child.geometry) child.geometry.dispose();
    if (child.material) {
      if (Array.isArray(child.material)) child.material.forEach(m => m.dispose());
      else child.material.dispose();
    }
  }
}

function mount(canvas, catalog, payload) {
  const renderer = new THREE.WebGLRenderer({ canvas, antialias: true, alpha: true });
  renderer.setClearColor(0x000000, 0);
  renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2));

  const scene = new THREE.Scene();
  const width = canvas.clientWidth || 640;
  const height = canvas.clientHeight || 420;
  const camera = new THREE.PerspectiveCamera(42, width / height, 0.1, 500);
  const controls = new OrbitControls(camera, canvas);
  controls.enableDamping = true;
  controls.dampingFactor = 0.08;

  scene.add(new THREE.HemisphereLight(0xfafae5, 0x1b2126, 2.2));
  const dirLight = new THREE.DirectionalLight(0xffffff, 1.8);
  dirLight.position.set(10, 18, 12);
  scene.add(dirLight);

  const latticeGroup = new THREE.Group();
  const moduleGroup = new THREE.Group();
  scene.add(latticeGroup, moduleGroup);

  const cellSize = catalog.cellSizeMetres || 2;
  const sections = resolveSections(catalog, payload.layout);
  const sectionMap = new Map(sections.map(s => [s.id, s]));
  const modMap = new Map((catalog.modules || []).map(m => [m.typeId, m]));
  const bounds = new THREE.Box3();
  const sprite = getSquareSprite();

  const rootPoints = [];
  const attachedPoints = [];
  const extPoints = [];
  for (const section of sections) {
    const part = catalog.partTypes[String(section.partTypeId)];
    if (!part) continue;
    const seen = new Set();
    const bucket = section.root ? rootPoints : attachedPoints;
    for (const [cx, cy, cz] of part.cells || []) {
      for (const [dx, dy, dz] of CUBE_CORNERS) {
        const vx = cx + dx, vy = cy + dy, vz = cz + dz;
        const key = `${vx},${vy},${vz}`;
        if (seen.has(key)) continue;
        seen.add(key);
        const wp = sectionWorldPoint(section, part, [vx, vy, vz], cellSize);
        bucket.push(wp.x, wp.y, wp.z);
      }
    }
    for (const ec of part.exteriorCells || []) {
      const wp = sectionWorldPoint(section, part, [ec.cell[0] + 0.5, ec.cell[1] + 0.5, ec.cell[2] + 0.5], cellSize);
      extPoints.push(wp.x, wp.y, wp.z);
    }
  }
  addPointsBatch(latticeGroup, bounds, attachedPoints, sprite, ATTACHED_LATTICE_COLOR, 4.2, 0.55);
  addPointsBatch(latticeGroup, bounds, rootPoints, sprite, ROOT_LATTICE_COLOR, 6.0, 0.96);
  addPointsBatch(latticeGroup, bounds, extPoints, sprite, EXTERIOR_DOT_COLOR, 4.0, 0.3);

  for (const item of payload.items || []) {
    const section = sectionMap.get(item.sectionId || '0');
    const part = section && catalog.partTypes[String(section.partTypeId)];
    if (!section || !part) continue;
    const box = resolveItemBox(item, part, cellSize);
    if (!box) continue;
    const mod = modMap.get(item.typeId) || { behavior: 'generic', system: 'utility', placement: item.kind === 'interior' ? 'interior' : 'exterior' };
    const placement = item.kind === 'interior' ? 'interior' : 'exterior';
    const geo = new THREE.BoxGeometry(box.dimensions[0], box.dimensions[1], box.dimensions[2]);
    const tex = getModuleTexture(mod, placement);
    const mat = new THREE.MeshStandardMaterial({
      ...(tex ? { map: tex } : { color: placement === 'exterior' ? 0xff4700 : 0x72b886 }),
      roughness: 0.65,
      metalness: 0.15,
    });
    const mesh = new THREE.Mesh(geo, mat);
    const pos = sectionWorldPoint(section, part, box.center, cellSize);
    mesh.position.copy(pos);
    mesh.quaternion.copy(section.rotation);
    moduleGroup.add(mesh);

    const edges = new THREE.LineSegments(
      new THREE.EdgesGeometry(geo),
      new THREE.LineBasicMaterial({ color: EDGE_NORMAL_COLOR, transparent: true, opacity: 0.85 }),
    );
    edges.position.copy(pos);
    edges.quaternion.copy(section.rotation);
    moduleGroup.add(edges);
  }

  function resetView() {
    if (bounds.isEmpty()) return;
    const center = bounds.getCenter(new THREE.Vector3());
    const size = bounds.getSize(new THREE.Vector3());
    const span = Math.max(size.x, size.y, size.z, 4);
    controls.target.copy(center);
    camera.position.copy(center).add(new THREE.Vector3(span * 0.9, span * 0.72, span * 1.05));
    camera.far = Math.max(500, span * 12);
    camera.updateProjectionMatrix();
    controls.update();
  }
  resetView();

  function syncSize() {
    const w = Math.floor(canvas.clientWidth);
    const h = Math.floor(canvas.clientHeight);
    if (w <= 0 || h <= 0) return false;
    if (canvas.width !== w || canvas.height !== h) {
      renderer.setSize(w, h, false);
      camera.aspect = w / h;
      camera.updateProjectionMatrix();
    }
    return true;
  }

  const observer = new ResizeObserver(() => { try { syncSize(); } catch {} });
  if (canvas.parentElement) observer.observe(canvas.parentElement);

  let rafId = 0;
  let running = true;
  function tick() {
    if (!running) return;
    rafId = requestAnimationFrame(tick);
    if (!syncSize()) return;
    controls.update();
    try { renderer.render(scene, camera); } catch {}
  }
  tick();

  return {
    resetView,
    destroy() {
      running = false;
      cancelAnimationFrame(rafId);
      observer.disconnect();
      disposeGroup(latticeGroup);
      disposeGroup(moduleGroup);
      if (sprite) sprite.dispose();
      controls.dispose();
      renderer.dispose();
    },
  };
}

window.ReapersFitPreview = { mount };
