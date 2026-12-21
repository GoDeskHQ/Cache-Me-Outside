import { useEffect, useRef } from "react";
import * as THREE from "three";
import { OrbitControls } from "three/examples/jsm/controls/OrbitControls.js";

export interface CacheVaultSceneProps {
  variant: "hero" | "backdrop";
  onReady?: () => void;
  onStageChange?: (stage: 1 | 2 | 3 | 4) => void;
}

// Cache Me Outside 60/30/10 palette constants (clean-room GoDesk tokens)
const PALETTE = {
  night: 0x101614,
  forest: 0x17211d,
  gold: 0xe7b56a,
  apricot: 0xf0c48a,
  mint: 0x9be7c4,
  cream: 0xf6f1e7,
} as const;

export default function CacheVaultScene({ variant, onReady, onStageChange }: CacheVaultSceneProps) {
  const hostRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;

    let disposed = false;
    let rafId = 0;
    let isVisible = true;
    let isHidden = document.hidden;

    const width = Math.max(host.clientWidth || 480, 200);
    const height = Math.max(host.clientHeight || 360, 200);

    const renderer = new THREE.WebGLRenderer({
      antialias: true,
      alpha: true,
      powerPreference: "high-performance",
    });
    renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2));
    renderer.setSize(width, height);
    renderer.toneMapping = THREE.ACESFilmicToneMapping;
    renderer.toneMappingExposure = variant === "backdrop" ? 0.95 : 1.15;
    renderer.domElement.className = "vault3d__canvas";
    renderer.domElement.setAttribute("aria-hidden", "true");
    host.appendChild(renderer.domElement);

    const scene = new THREE.Scene();

    const camera = new THREE.PerspectiveCamera(42, width / height, 0.1, 100);
    camera.position.set(0, variant === "backdrop" ? 1.15 : 1.45, variant === "backdrop" ? 6.6 : 5.4);

    // Stage 4: Smooth OrbitControls with gentle auto-rotate
    const controls = new OrbitControls(camera, renderer.domElement);
    controls.enableDamping = true;
    controls.dampingFactor = 0.055;
    controls.enableZoom = false;
    controls.enablePan = false;
    controls.enableRotate = variant === "hero";
    controls.autoRotate = true;
    controls.autoRotateSpeed = variant === "backdrop" ? 0.35 : 0.75;
    controls.minPolarAngle = Math.PI * 0.28;
    controls.maxPolarAngle = Math.PI * 0.72;

    // Lighting tailored to dark-void crystalline facets
    const ambient = new THREE.AmbientLight(PALETTE.cream, 0.55);
    scene.add(ambient);

    const keyLight = new THREE.DirectionalLight(PALETTE.gold, 2.2);
    keyLight.position.set(4.5, 5.2, 4.0);
    scene.add(keyLight);

    const rimLight = new THREE.DirectionalLight(PALETTE.mint, 1.45);
    rimLight.position.set(-4.8, -2.2, -3.5);
    scene.add(rimLight);

    const coreLight = new THREE.PointLight(PALETTE.gold, 1.8, 9, 2);
    coreLight.position.set(0, 0, 0);
    scene.add(coreLight);

    const vaultGroup = new THREE.Group();
    scene.add(vaultGroup);

    const disposables: { dispose: () => void }[] = [];
    const track = <T extends { dispose: () => void }>(res: T): T => {
      disposables.push(res);
      return res;
    };

    // --- Central Crystalline Vault Core (faceted octahedron + inner icosahedron) ---
    const coreGeo = track(new THREE.OctahedronGeometry(0.92, 0));
    const coreWireMat = track(
      new THREE.MeshBasicMaterial({
        color: PALETTE.gold,
        wireframe: true,
        transparent: true,
        opacity: 0.9,
      })
    );
    const coreWire = new THREE.Mesh(coreGeo, coreWireMat);
    vaultGroup.add(coreWire);

    const coreSolidMat = track(
      new THREE.MeshStandardMaterial({
        color: PALETTE.forest,
        emissive: PALETTE.gold,
        emissiveIntensity: 0.14,
        metalness: 0.65,
        roughness: 0.22,
        flatShading: true,
        transparent: true,
        opacity: 0,
      })
    );
    const coreSolid = new THREE.Mesh(coreGeo, coreSolidMat);
    vaultGroup.add(coreSolid);

    const innerGeo = track(new THREE.IcosahedronGeometry(0.42, 0));
    const innerMat = track(
      new THREE.MeshStandardMaterial({
        color: PALETTE.mint,
        emissive: PALETTE.mint,
        emissiveIntensity: 0.45,
        metalness: 0.2,
        roughness: 0.15,
        flatShading: true,
        transparent: true,
        opacity: 0,
      })
    );
    const innerCore = new THREE.Mesh(innerGeo, innerMat);
    vaultGroup.add(innerCore);

    // --- Three Concentric Crystalline Memory Rings (L1 / L2 / L3 cache tiers) ---
    const ringConfigs = [
      { radius: 1.52, tube: 0.048, segments: 6, color: PALETTE.gold, tiltX: 0.42, tiltZ: 0.18, speed: 0.32 },
      { radius: 2.08, tube: 0.036, segments: 8, color: PALETTE.mint, tiltX: -0.58, tiltZ: 0.34, speed: -0.22 },
      { radius: 2.64, tube: 0.026, segments: 12, color: PALETTE.apricot, tiltX: 0.24, tiltZ: -0.46, speed: 0.14 },
    ];

    const ringGroups: {
      group: THREE.Group;
      wireMat: THREE.MeshBasicMaterial;
      solidMat: THREE.MeshStandardMaterial;
      speed: number;
      cells: THREE.Mesh[];
    }[] = [];

    const cellGeo = track(new THREE.BoxGeometry(0.14, 0.14, 0.14));

    for (const cfg of ringConfigs) {
      const g = new THREE.Group();
      g.rotation.set(cfg.tiltX, 0, cfg.tiltZ);

      const torusGeo = track(new THREE.TorusGeometry(cfg.radius, cfg.tube, 6, cfg.segments * 6));
      const wireMat = track(
        new THREE.MeshBasicMaterial({
          color: cfg.color,
          wireframe: true,
          transparent: true,
          opacity: 0.85,
        })
      );
      const wireMesh = new THREE.Mesh(torusGeo, wireMat);
      g.add(wireMesh);

      const solidMat = track(
        new THREE.MeshStandardMaterial({
          color: PALETTE.forest,
          emissive: cfg.color,
          emissiveIntensity: 0.24,
          metalness: 0.72,
          roughness: 0.24,
          flatShading: true,
          transparent: true,
          opacity: 0,
        })
      );
      const solidMesh = new THREE.Mesh(torusGeo, solidMat);
      g.add(solidMesh);

      // Crystalline memory cells studded around each ring
      const cells: THREE.Mesh[] = [];
      const cellMat = track(
        new THREE.MeshStandardMaterial({
          color: cfg.color,
          emissive: cfg.color,
          emissiveIntensity: 0.38,
          metalness: 0.45,
          roughness: 0.2,
          transparent: true,
          opacity: 0,
        })
      );
      for (let i = 0; i < cfg.segments; i++) {
        const angle = (i / cfg.segments) * Math.PI * 2;
        const cell = new THREE.Mesh(cellGeo, cellMat);
        cell.position.set(Math.cos(angle) * cfg.radius, Math.sin(angle) * cfg.radius, 0);
        cell.rotation.set(Math.PI * 0.25, Math.PI * 0.25, angle);
        g.add(cell);
        cells.push(cell);
      }

      vaultGroup.add(g);
      ringGroups.push({ group: g, wireMat, solidMat, speed: cfg.speed, cells });
    }

    // --- Stage 1 Growth Lattice Trace Points ---
    const traceCount = 180;
    const tracePositions = new Float32Array(traceCount * 3);
    const traceTargets = new Float32Array(traceCount * 3);
    for (let i = 0; i < traceCount; i++) {
      const ring = ringConfigs[i % ringConfigs.length];
      const theta = (i / traceCount) * Math.PI * 2 * 3;
      const spread = (i % 7 - 3) * 0.08;
      traceTargets[i * 3] = Math.cos(theta) * (ring.radius + spread);
      traceTargets[i * 3 + 1] = Math.sin(theta) * (ring.radius + spread) * 0.65;
      traceTargets[i * 3 + 2] = Math.sin(theta * 2) * 0.9;
      tracePositions[i * 3] = 0;
      tracePositions[i * 3 + 1] = 0;
      tracePositions[i * 3 + 2] = 0;
    }
    const traceGeo = track(new THREE.BufferGeometry());
    traceGeo.setAttribute("position", new THREE.BufferAttribute(tracePositions, 3));
    const traceMat = track(
      new THREE.PointsMaterial({
        color: PALETTE.gold,
        size: 0.055,
        transparent: true,
        opacity: 0.9,
        depthWrite: false,
      })
    );
    const tracePoints = new THREE.Points(traceGeo, traceMat);
    vaultGroup.add(tracePoints);

    // --- Stage 3 Ambient Data-Packet Particles ---
    const packetCount = variant === "backdrop" ? 56 : 84;
    const packetPos = new Float32Array(packetCount * 3);
    const packetMeta: { radius: number; angle: number; speed: number; tilt: number; yAmp: number }[] = [];
    for (let i = 0; i < packetCount; i++) {
      const r = 1.25 + (i % 14) * 0.16;
      const angle = (i / packetCount) * Math.PI * 2 * 5;
      const speed = (i % 2 === 0 ? 1 : -1) * (0.28 + (i % 5) * 0.09);
      const tilt = ((i % 9) - 4) * 0.18;
      const yAmp = 0.25 + (i % 4) * 0.18;
      packetMeta.push({ radius: r, angle, speed, tilt, yAmp });
      packetPos[i * 3] = Math.cos(angle) * r;
      packetPos[i * 3 + 1] = Math.sin(angle) * yAmp;
      packetPos[i * 3 + 2] = Math.sin(angle) * r;
    }
    const packetGeo = track(new THREE.BufferGeometry());
    packetGeo.setAttribute("position", new THREE.BufferAttribute(packetPos, 3));
    const packetMat = track(
      new THREE.PointsMaterial({
        color: PALETTE.mint,
        size: variant === "backdrop" ? 0.05 : 0.065,
        transparent: true,
        opacity: 0,
        depthWrite: false,
      })
    );
    const packetPoints = new THREE.Points(packetGeo, packetMat);
    vaultGroup.add(packetPoints);

    // Resize observer
    const resize = () => {
      if (disposed || !host) return;
      const w = Math.max(host.clientWidth, 200);
      const h = Math.max(host.clientHeight, 200);
      camera.aspect = w / h;
      camera.updateProjectionMatrix();
      renderer.setSize(w, h);
    };
    const ro = typeof ResizeObserver !== "undefined" ? new ResizeObserver(resize) : null;
    ro?.observe(host);

    // Visibility & offscreen pause guardrails
    const onVis = () => {
      isHidden = document.hidden;
    };
    document.addEventListener("visibilitychange", onVis);

    const io =
      typeof IntersectionObserver !== "undefined"
        ? new IntersectionObserver(
            (entries) => {
              isVisible = entries.some((e) => e.isIntersecting);
            },
            { threshold: 0.05 }
          )
        : null;
    io?.observe(host);

    const clock = new THREE.Clock();
    let elapsed = 0;
    let lastStage: 1 | 2 | 3 | 4 = 1;
    onStageChange?.(1);
    onReady?.();

    const easeOutCubic = (t: number) => 1 - Math.pow(1 - Math.min(1, Math.max(0, t)), 3);

    const tick = () => {
      if (disposed) return;
      rafId = window.requestAnimationFrame(tick);

      const dt = Math.min(clock.getDelta(), 0.05);
      if (isHidden || !isVisible) return;

      elapsed += dt;

      // Stage 1 (0.0s -> 1.8s): Wireframe & particle lattice procedural growth
      const growth = easeOutCubic(elapsed / 1.8);
      vaultGroup.scale.setScalar(0.18 + 0.82 * growth);

      const posAttr = traceGeo.getAttribute("position") as THREE.BufferAttribute;
      for (let i = 0; i < traceCount; i++) {
        posAttr.setXYZ(
          i,
          traceTargets[i * 3] * growth,
          traceTargets[i * 3 + 1] * growth,
          traceTargets[i * 3 + 2] * growth
        );
      }
      posAttr.needsUpdate = true;

      // Stage 2 (1.6s -> 3.2s): Solid crystalline materialization
      const solidT = easeOutCubic((elapsed - 1.6) / 1.6);
      coreSolidMat.opacity = solidT * 0.92;
      innerMat.opacity = solidT * 0.95;
      coreWireMat.opacity = 0.9 - solidT * 0.62;
      traceMat.opacity = Math.max(0.18, 0.9 - solidT * 0.72);

      for (const r of ringGroups) {
        r.solidMat.opacity = solidT * 0.88;
        r.wireMat.opacity = 0.85 - solidT * 0.58;
        for (const c of r.cells) {
          (c.material as THREE.MeshStandardMaterial).opacity = solidT * 0.95;
        }
      }

      // Stage 3 (3.0s+): Ambient data-packet stream
      const packetT = easeOutCubic((elapsed - 3.0) / 1.2);
      packetMat.opacity = packetT * (variant === "backdrop" ? 0.6 : 0.85);
      if (packetT > 0.01) {
        const pAttr = packetGeo.getAttribute("position") as THREE.BufferAttribute;
        for (let i = 0; i < packetCount; i++) {
          const m = packetMeta[i];
          const a = m.angle + elapsed * m.speed;
          const x = Math.cos(a) * m.radius;
          const z = Math.sin(a) * m.radius;
          const y = Math.sin(a * 1.5 + m.tilt) * m.yAmp;
          pAttr.setXYZ(i, x, y, z);
        }
        pAttr.needsUpdate = true;
      }

      // Continuous gentle crystalline motion
      coreSolid.rotation.y = elapsed * 0.35;
      coreWire.rotation.y = elapsed * 0.35;
      innerCore.rotation.x = -elapsed * 0.6;
      innerCore.rotation.y = -elapsed * 0.45;
      for (const r of ringGroups) {
        r.group.rotation.y += dt * r.speed;
      }

      // Stage indicator callbacks
      const nextStage: 1 | 2 | 3 | 4 = elapsed < 1.6 ? 1 : elapsed < 3.0 ? 2 : elapsed < 4.2 ? 3 : 4;
      if (nextStage !== lastStage) {
        lastStage = nextStage;
        onStageChange?.(nextStage);
      }

      controls.update();
      renderer.render(scene, camera);
    };

    rafId = window.requestAnimationFrame(tick);

    return () => {
      disposed = true;
      window.cancelAnimationFrame(rafId);
      document.removeEventListener("visibilitychange", onVis);
      ro?.disconnect();
      io?.disconnect();
      controls.dispose();
      for (const d of disposables) d.dispose();
      renderer.dispose();
      if (renderer.domElement.parentNode === host) {
        host.removeChild(renderer.domElement);
      }
    };
  }, [variant, onReady, onStageChange]);

  return <div ref={hostRef} className="vault3d__host" />;
}
