// Shared line icons and the original, locally rendered Mesh ribbon.
(() => {
  const paths = {
    compose:'M14.5 5.5l4 4M5 19l4.5-1 11-11a2.8 2.8 0 0 0-4-4l-11 11z',
    chat:'M20 11.7a8.4 8.4 0 0 1-8.5 8.2 9.9 9.9 0 0 1-3.5-.6L3.7 20l.8-4.1A8.2 8.2 0 1 1 20 11.7z',
    tasks:'M9 5h11M9 12h11M9 19h11M3 5l1 1 2-3M3 12l1 1 2-3M3 19l1 1 2-3',
    memory:'M3.2 5.1c3.5-.8 6.1-.2 8.8 1.4 2.7-1.6 5.3-2.2 8.8-1.4v13c-3.7-.6-6.3-.2-8.8 1.3-2.5-1.5-5.1-1.9-8.8-1.3z M12 6.5v13',
    devices:'M4 4.5h13a1.5 1.5 0 0 1 1.5 1.5v3M12 15.5H4A1.5 1.5 0 0 1 2.5 14V6A1.5 1.5 0 0 1 4 4.5z M9 15.5v3M6 18.5h6 M16 10.5h4.5a1 1 0 0 1 1 1V20a1 1 0 0 1-1 1H16a1 1 0 0 1-1-1v-8.5a1 1 0 0 1 1-1z',
    sliders:'M3 6h3m5 0h10M3 12h11m5 0h2M3 18h3m5 0h10 M11 6a2.4 2.4 0 1 1-4.8 0 2.4 2.4 0 1 1 4.8 0z M19 12a2.4 2.4 0 1 1-4.8 0 2.4 2.4 0 1 1 4.8 0z M11 18a2.4 2.4 0 1 1-4.8 0 2.4 2.4 0 1 1 4.8 0z',
    profile:'M5 7a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2v11a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2z M9 14.5q3-2.5 6 0 M14.2 10a2.2 2.2 0 1 1-4.4 0 2.2 2.2 0 1 1 4.4 0z',
    box:'M4 8h16v12H4z M3 4h18v4H3z M9 12h6',
    side:'M3 5h18v14H3z M9 5v14', arrow:'M12 19V5m-6 6 6-6 6 6',close:'M6 6l12 12M18 6 6 18',
    chevron:'M9 6l6 6-6 6', screen:'M3 4h18v13H3z M12 17v3m-4 0h8',
    spark:'M12 2c.7 6 3.3 8.7 9 10-5.7 1.3-8.3 4-9 10-.8-6-3.4-8.7-9-10 5.6-1.3 8.2-4 9-10z',
    plug:'M9 3v5m6-5v5M6 8h12v2a6 6 0 0 1-12 0z M12 16v5',
    edit:'M4 19l4-1 11-11-3-3L5 15z', plus:'M12 4v16M4 12h16',
    back:'M20 12H4m7-7-7 7 7 7', timer:'M12 4a8 8 0 1 1-.01 0z M12 7v5l3 2', check:'M4 12l5 5L20 6'
  };
  function icon(name){
    const c=document.createElement('canvas');c.className='glyph';c.setAttribute('aria-hidden','true');
    c.width=c.height=72;const ctx=c.getContext('2d');ctx.scale(3,3);
    ctx.strokeStyle='#64677b';ctx.lineWidth=1.65;ctx.lineJoin=ctx.lineCap='round';ctx.stroke(new Path2D(paths[name]));return c;
  }
  window.meshIcon=icon;
  for(const el of document.querySelectorAll('[data-icon]'))el.prepend(icon(el.dataset.icon));

  // A folded pearlescent band. Light and depth are evaluated on the surface so the
  // same transparent image works on both light and dark backgrounds, at any scale.
  function ribbon(canvas){
    const w=canvas.width=480,h=canvas.height=340;
    const ctx=canvas.getContext('2d'),image=ctx.createImageData(w,h),rgba=image.data;
    const depth=new Float32Array(w*h).fill(-Infinity),tau=2*Math.PI;
    function point(u,v){
      const r=1+.10*Math.cos(3*u+.45), twist=1.5*u+.32;
      const a=.46*Math.cos(v),b=.19*Math.sin(v);
      const radial=r+a*Math.cos(twist)-b*Math.sin(twist);
      const x=radial*Math.cos(u),y=radial*Math.sin(u),z=.26*Math.sin(2*u+.7)+a*Math.sin(twist)+b*Math.cos(twist);
      const yy=.72*y-.694*z,zz=.694*y+.72*z;
      return [.945*x-.327*yy,.327*x+.945*yy,zz];
    }
    function vertex(u,v){
      const p=point(u,v),a=point(u+.001,v),b=point(u,v+.001);
      const tangent=a.map((x,i)=>x-p[i]),across=b.map((x,i)=>x-p[i]);
      let nx=tangent[1]*across[2]-tangent[2]*across[1],ny=tangent[2]*across[0]-tangent[0]*across[2],nz=tangent[0]*across[1]-tangent[1]*across[0];
      const len=Math.hypot(nx,ny,nz);nx/=len;ny/=len;nz/=len;
      if(nz<0){nx=-nx;ny=-ny;nz=-nz}
      const light=Math.max(0,-.47*nx+.63*ny+.62*nz),edge=Math.pow(1-nz,2);
      const shine=Math.pow(Math.max(0,-.32*nx+.41*ny+.85*nz),16);
      const cool=(1+Math.cos(u-.8))/2;
      const tint=[(118+37*cool),(94+23*cool),(202+28*cool)];
      const rgb=tint.map((c,i)=>Math.min(255,c*(.52+.56*light)+[53,48,52][i]*light+100*shine+29*edge));
      return [w*.455+120*p[0],h*.487-120*p[1],p[2],...rgb];
    }
    function triangle(a,b,c){
      const denom=(b[1]-c[1])*(a[0]-c[0])+(c[0]-b[0])*(a[1]-c[1]);
      if(Math.abs(denom)<.001)return;
      const x0=Math.max(0,Math.floor(Math.min(a[0],b[0],c[0]))),x1=Math.min(w-1,Math.ceil(Math.max(a[0],b[0],c[0])));
      const y0=Math.max(0,Math.floor(Math.min(a[1],b[1],c[1]))),y1=Math.min(h-1,Math.ceil(Math.max(a[1],b[1],c[1])));
      for(let y=y0;y<=y1;y++)for(let x=x0;x<=x1;x++){
        const f=((b[1]-c[1])*(x-c[0])+(c[0]-b[0])*(y-c[1]))/denom;
        const g=((c[1]-a[1])*(x-c[0])+(a[0]-c[0])*(y-c[1]))/denom,k=1-f-g;
        if(Math.min(f,g,k)<-.002)continue;const z=f*a[2]+g*b[2]+k*c[2],i=y*w+x;
        if(z<depth[i])continue;depth[i]=z;
        for(let ch=0;ch<3;ch++)rgba[i*4+ch]=f*a[3+ch]+g*b[3+ch]+k*c[3+ch];rgba[i*4+3]=255;
      }
    }
    let prev;for(let i=0;i<=160;i++){
      const row=Array.from({length:49},(_,j)=>vertex(tau*i/160,tau*j/48));
      if(prev)for(let j=0;j<48;j++){triangle(prev[j],row[j],row[j+1]);triangle(prev[j],row[j+1],prev[j+1])}
      prev=row;
    }
    ctx.putImageData(image,0,0);
  }
  const canvases=document.querySelectorAll('.ribbon');if(canvases.length){
    ribbon(canvases[0]);for(const c of [...canvases].slice(1)){c.width=480;c.height=340;c.getContext('2d').drawImage(canvases[0],0,0)}
  }
})();
