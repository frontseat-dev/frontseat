import { createRoot } from 'react-dom/client'
import './style.css'

function App({ title }: { title: string }) {
  return <h1>{title}</h1>
}

createRoot(document.getElementById('root')!).render(<App title="FrontseatReactPage" />)
